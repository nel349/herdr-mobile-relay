package coordinator

import (
	"reflect"
	"strings"
	"testing"
)

func TestBranchLaunchArgs(t *testing.T) {
	tests := []struct {
		name    string
		kind    string
		model   string
		forkID  string
		want    []string
		wantErr string
	}{
		{
			name: "empty options produce no extra args",
			kind: "claude",
			want: nil,
		},
		{
			name:  "claude model only",
			kind:  "claude",
			model: "opus",
			want:  []string{"--model", "opus"},
		},
		{
			name:   "claude native fork with model",
			kind:   "claude",
			model:  "sonnet",
			forkID: "8b9a1f2c-1234-4567-890a-bcdef0123456",
			want:   []string{"--resume", "8b9a1f2c-1234-4567-890a-bcdef0123456", "--fork-session", "--model", "sonnet"},
		},
		{
			name:  "antigravity model",
			kind:  "agy",
			model: "gemini-4-neon-high",
			want:  []string{"--model", "gemini-4-neon-high"},
		},
		{
			name:  "codex model",
			kind:  "codex",
			model: "o3",
			want:  []string{"--model", "o3"},
		},
		{
			name:    "rejects fork on non-claude agent",
			kind:    "agy",
			forkID:  "abc-123",
			wantErr: "only supported for Claude",
		},
		{
			name:    "rejects model on unsupported agent",
			kind:    "hermes",
			model:   "opus",
			wantErr: "not supported for hermes",
		},
		{
			name:    "rejects flag injection in model",
			kind:    "claude",
			model:   "--dangerously-skip-permissions",
			wantErr: "invalid characters",
		},
		{
			name:    "rejects spaces in fork session id",
			kind:    "claude",
			forkID:  "abc --dangerously-skip-permissions",
			wantErr: "invalid characters",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := branchLaunchArgs(tc.kind, tc.model, tc.forkID)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("branchLaunchArgs(%q, %q, %q) err = %v, want substring %q", tc.kind, tc.model, tc.forkID, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("branchLaunchArgs() unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("branchLaunchArgs() = %#v, want %#v", got, tc.want)
			}
		})
	}
}
