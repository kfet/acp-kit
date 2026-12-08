package state

import (
	"errors"
	"io/fs"
	"testing"
)

type flakyMkdir struct{ fails, calls int }

func (f *flakyMkdir) MkdirAll(string, fs.FileMode) error {
	f.calls++
	if f.calls <= f.fails {
		return &fs.PathError{Op: "mkdirat", Path: "convs", Err: fs.ErrExist}
	}
	return nil
}

func TestMkdirAllRetriesConcurrentCreate(t *testing.T) {
	f := &flakyMkdir{fails: 1}
	if err := mkdirAll(f, "convs/k"); err != nil || f.calls != 2 {
		t.Fatalf("err %v after %d calls", err, f.calls)
	}
	f = &flakyMkdir{fails: 99}
	if err := mkdirAll(f, "convs/k"); !errors.Is(err, fs.ErrExist) || f.calls != 3 {
		t.Fatalf("err %v after %d calls, want ErrExist after 3", err, f.calls)
	}
}
