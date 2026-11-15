package conversation

import (
	"encoding/hex"
	"hash"
	"os"
)

// snapshotScanState is what indexing has accumulated when a scan reaches the
// end of its captured range, before the end-of-scan adjustments. A later
// snapshot of the same transcript continues from it.
type snapshotScanState struct {
	diagnostics BrowseDiagnostics
	plan        *OMOTodoState
	todoSeen    bool
	todoValid   bool
}

func (state snapshotScanState) clone() snapshotScanState {
	state.plan = cloneTodo(state.plan)
	return state
}

// priorSnapshotFor finds the ready snapshot this job can continue from: the
// same conversation scope and source revision, the same file, and a captured
// end no later than this job's. Of several, the one that indexed the most
// wins. The returned job is retained so it cannot be evicted while its index
// is copied; the caller releases it.
//
// A Claude Code transcript only grows, and each fresh open of the
// conversation asks for a new snapshot because the recent window moved. Without
// this, every one of those snapshots indexed the whole transcript again.
func (b *Browser) priorSnapshotFor(job *browseJob) *browseJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	job.mu.RLock()
	scopeID := job.scopeID
	revision := job.source.revision
	info := job.source.info
	end := job.source.end
	job.mu.RUnlock()
	if info == nil {
		return nil
	}
	var best *browseJob
	var bestEnd int64
	for _, candidate := range b.jobs {
		if candidate == job {
			continue
		}
		candidate.mu.RLock()
		usable := !candidate.retired && candidate.state == BrowseReady && candidate.scanComplete &&
			candidate.chainContextID == "" && candidate.scopeID == scopeID &&
			candidate.source.revision == revision && candidate.index != nil && candidate.sourceDigest != "" &&
			candidate.source.end > 0 && candidate.source.end <= end &&
			candidate.source.info != nil && os.SameFile(candidate.source.info, info)
		candidateEnd := candidate.source.end
		candidate.mu.RUnlock()
		if usable && (best == nil || candidateEnd > bestEnd) {
			best, bestEnd = candidate, candidateEnd
		}
	}
	if best == nil {
		return nil
	}
	best.mu.Lock()
	defer best.mu.Unlock()
	if best.retired {
		return nil
	}
	best.readers++
	return best
}

// lastByteWriter forwards to a digest and remembers the last byte written, so
// the prefix check can confirm the earlier scan ended on a complete record.
type lastByteWriter struct {
	digest hash.Hash
	last   byte
	wrote  bool
}

func (w *lastByteWriter) Write(data []byte) (int, error) {
	if len(data) > 0 {
		w.last = data[len(data)-1]
		w.wrote = true
	}
	return w.digest.Write(data)
}

// seedSnapshotFromPrior starts this job's index from an earlier snapshot of
// the same transcript, when the bytes that snapshot indexed are still the
// bytes on disk. It returns the offset indexing continues from and the
// accumulators to continue with; digest then holds the digest of the bytes
// before that offset, so the scan's digest still covers the whole captured
// range.
//
// The prefix is authenticated by reading it again and comparing it with the
// earlier snapshot's full digest, and it must end with a newline, since a
// trailing fragment at the old end may be the first part of a longer record.
// On any mismatch or error the job keeps its empty index and the digest is
// reset, so the caller indexes from the start exactly as before. Only an
// index that could not be restored is returned as an error.
func (b *Browser) seedSnapshotFromPrior(job *browseJob, file *os.File, digest hash.Hash) (int64, snapshotScanState, error) {
	base := b.priorSnapshotFor(job)
	if base == nil {
		return 0, snapshotScanState{}, nil
	}
	defer b.releaseJob(base)
	base.mu.RLock()
	baseEnd := base.source.end
	baseDigest := base.sourceDigest
	baseScan := base.scan.clone()
	baseIndex := base.index
	base.mu.RUnlock()
	if baseIndex == nil {
		return 0, snapshotScanState{}, nil
	}
	prefix := &lastByteWriter{digest: digest}
	var scanned int64
	err := writeFileRangeObserved(b.ctx, file, 0, baseEnd, prefix, func() error {
		if !b.jobHasInterest(job) {
			return errJSONLCheckpoint
		}
		return nil
	}, func(bytes int64) error {
		_ = b.observeBackgroundRead(bytes)
		scanned += bytes
		job.mu.Lock()
		job.scannedBytes = scanned
		job.mu.Unlock()
		return nil
	})
	if err != nil || !prefix.wrote || prefix.last != '\n' || hex.EncodeToString(digest.Sum(nil)) != baseDigest {
		digest.Reset()
		job.mu.Lock()
		job.scannedBytes = 0
		job.mu.Unlock()
		return 0, snapshotScanState{}, nil
	}
	job.mu.RLock()
	index := job.index
	job.mu.RUnlock()
	copied, err := index.replaceFrom(baseIndex)
	if err != nil {
		return 0, snapshotScanState{}, err
	}
	if !copied {
		digest.Reset()
		job.mu.Lock()
		job.scannedBytes = 0
		job.mu.Unlock()
		return 0, snapshotScanState{}, nil
	}
	return baseEnd, baseScan, nil
}

// retireSupersededSnapshots removes the older ready snapshots of the
// transcript that ready has just indexed further: same scope, revision and
// file, a smaller captured end, outside a Claude chain. A live session gets a
// new snapshot on nearly every open, and each one of a long transcript takes
// about as much space as the transcript's projection; kept until their
// expiry, a handful of reopens filled the cache and the next one failed with
// index_capacity_exceeded.
//
// A retired snapshot leaves the job table at once, so its cursors get the
// existing cursor_expired answer and the reader starts again from the latest
// messages, which now lead to the newer snapshot. Keeping it alive for those
// cursors would mean keeping exactly the snapshots that fill the cache. A read
// already in flight keeps the files until it finishes (see releaseJob).
func (b *Browser) retireSupersededSnapshots(ready *browseJob) {
	ready.mu.RLock()
	scopeID := ready.scopeID
	revision := ready.source.revision
	info := ready.source.info
	end := ready.source.end
	usable := ready.state == BrowseReady && ready.chainContextID == "" && info != nil
	ready.mu.RUnlock()
	if !usable {
		return
	}
	var retired []expiredJob
	b.mu.Lock()
	if b.jobs[ready.id] != ready {
		b.mu.Unlock()
		return
	}
	for id, candidate := range b.jobs {
		if candidate == ready {
			continue
		}
		candidate.mu.Lock()
		superseded := !candidate.retired && candidate.state == BrowseReady && !candidate.running && !candidate.queued &&
			candidate.chainContextID == "" && candidate.scopeID == scopeID && candidate.source.revision == revision &&
			candidate.source.end < end && candidate.source.info != nil && os.SameFile(candidate.source.info, info)
		if superseded {
			candidate.retired = true
			delete(b.jobs, id)
			if b.dedup[candidate.dedupKey] == id {
				delete(b.dedup, candidate.dedupKey)
			}
			if candidate.readers == 0 {
				retired = append(retired, expiredJob{index: candidate.index, sourceFile: candidate.source.file})
				candidate.index = nil
				candidate.source.file = nil
			}
		}
		candidate.mu.Unlock()
	}
	b.mu.Unlock()
	for _, item := range retired {
		if item.sourceFile != nil {
			_ = item.sourceFile.Close()
		}
		if item.index != nil {
			_ = item.index.remove()
		}
	}
}
