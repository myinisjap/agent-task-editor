package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunDBTool_Usage(t *testing.T) {
	var out, errb bytes.Buffer
	if rc := runDBTool(nil, &out, &errb); rc != 2 {
		t.Errorf("rc=%d", rc)
	}
	if rc := runDBTool([]string{"bogus"}, &out, &errb); rc != 1 {
		t.Errorf("rc=%d", rc)
	}
	if rc := runDBTool([]string{"check", "/nonexistent/x.db"}, &out, &errb); rc != 1 || !strings.Contains(errb.String(), "error:") {
		t.Errorf("rc=%d err=%s", rc, errb.String())
	}
	if rc := runDBTool([]string{"snapshot", "--db", ":memory:", "/tmp/x"}, &out, &errb); rc != 1 {
		t.Errorf("memory db accepted rc=%d", rc)
	}
}
