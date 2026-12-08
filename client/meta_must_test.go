package client

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"
)

func TestMustMeta(t *testing.T) {
	if mustMeta(nil) != nil || mustMeta(map[string]any{}) != nil {
		t.Fatal("empty map must give nil meta")
	}
	var s string
	if err := mustMeta(map[string]any{"k": "v"}).Get("k", &s); err != nil || s != "v" {
		t.Fatalf("got %q err=%v", s, err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("unencodable value must panic")
		}
	}()
	mustMeta(map[string]any{"k": make(chan int)})
}

func TestConnectRejectsUnencodableClientMeta(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	_, err := connect(context.Background(), Config{Command: []string{"x"}, Logger: discardLogger(), ClientMeta: map[string]any{"bad": make(chan int)}}, &exec.Cmd{}, w, r)
	if err == nil || !strings.Contains(err.Error(), "client _meta") {
		t.Fatalf("err = %v", err)
	}
}
