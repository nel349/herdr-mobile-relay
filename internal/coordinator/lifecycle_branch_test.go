package coordinator

import (
	"reflect"
	"strings"
	"testing"
)

func TestBranchLaunchArgs(t *testing.T) {
	tests := []struct {
		name         string
		kind         string
		model        string
		forkID       string
		approvalMode string
		want         []string
		wantErr      string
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
			name:         "claude native fork with model and auto approval",
			kind:         "claude",
			model:        "sonnet",
			forkID:       "8b9a1f2c-1234-4567-890a-bcdef0123456",
			approvalMode: "auto",
			want:         []string{"--resume", "8b9a1f2c-1234-4567-890a-bcdef0123456", "--fork-session", "--model", "sonnet", "--permission-mode", "auto"},
		},
		{
			name:         "antigravity model with bypass approval",
			kind:         "agy",
			model:        "gemini-4-neon-high",
			approvalMode: "bypass",
			want:         []string{"--model", "gemini-4-neon-high", "--dangerously-skip-permissions"},
		},
		{
			name:         "antigravity auto approval",
			kind:         "agy",
			approvalMode: "auto",
			want:         []string{"--mode", "auto"},
		},
		{
			name:         "codex model with auto approval",
			kind:         "codex",
			model:        "o3",
			approvalMode: "auto",
			want:         []string{"--model", "o3", "--approve-for-me"},
		},
		{
			name:         "codex bypass approval",
			kind:         "codex",
			approvalMode: "bypass",
			want:         []string{"--dangerously-bypass-approvals-and-sandbox"},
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
			name:         "rejects unknown approval mode",
			kind:         "claude",
			approvalMode: "everything",
			wantErr:      "must be default, auto, or bypass",
		},
		{
			name:         "rejects approval mode on unsupported agent",
			kind:         "hermes",
			approvalMode: "auto",
			wantErr:      "not supported for hermes",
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
			got, err := branchLaunchArgs(tc.kind, tc.model, tc.forkID, tc.approvalMode)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("branchLaunchArgs(%q, %q, %q, %q) err = %v, want substring %q", tc.kind, tc.model, tc.forkID, tc.approvalMode, err, tc.wantErr)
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
