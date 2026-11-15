package herdr

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
)

// A split asks Herdr for a shell to the right of the pane, in the folder given, and leaves the
// laptop's focus alone; the new pane comes back.
func TestPaneSplitOpensAShellBesideThePane(t *testing.T) {
	socketPath := filepath.Join(testSocketDir(t), "herdr.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	asked := make(chan map[string]any, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		var request struct {
			ID     string         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.NewDecoder(conn).Decode(&request) != nil {
			return
		}
		request.Params["method"] = request.Method
		asked <- request.Params
		_ = json.NewEncoder(conn).Encode(map[string]any{"id": request.ID, "result": map[string]any{
			"type": "pane_info",
			"pane": map[string]any{"pane_id": "w1:p9", "tab_id": "w1:t2", "cwd": "/work/app"},
		}})
	}()
	pane, err := NewClient("", socketPath).PaneSplit(context.Background(), "w1:p3", "/work/app")
	if err != nil {
		t.Fatalf("PaneSplit() error = %v", err)
	}
	params := <-asked
	if params["method"] != "pane.split" || params["target_pane_id"] != "w1:p3" || params["direction"] != "right" || params["cwd"] != "/work/app" || params["focus"] != false {
		t.Fatalf("pane.split params = %#v", params)
	}
	if pane.ID != "w1:p9" || pane.TabID != "w1:t2" || pane.Cwd != "/work/app" {
		t.Fatalf("PaneSplit() = %#v", pane)
	}
}

func TestPaneSplitRefusesAnAnswerWithoutAPane(t *testing.T) {
	socketPath, done := startUnaryTestSocket(t, "pane.split", map[string]any{"type": "pane_info"})
	if _, err := NewClient("", socketPath).PaneSplit(context.Background(), "w1:p3", ""); err == nil {
		t.Fatal("PaneSplit() accepted an answer with no pane")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
