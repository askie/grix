package handler

import "testing"

func TestCLIImportRequiresUniqueListedWorkspace(t *testing.T) {
	r := map[string]any{"agentSessionId": "s", "cwd": "/path", "importable": true}
	rows := []map[string]any{r}
	if !listedCLISession(rows, "s", "/path") || listedCLISession(rows, "s", "/other") || listedCLISession(rows, "t", "/path") || listedCLISession(append(rows, r), "s", "/path") {
		t.Fatal("session match")
	}
	r["aibotSessionId"] = "existing"
	if listedCLISession(rows, "s", "/path") {
		t.Fatal("already bound session")
	}
	delete(r, "aibotSessionId")
	delete(r, "importable")
	if listedCLISession(rows, "s", "/path") {
		t.Fatal("unadvertised import")
	}
}
