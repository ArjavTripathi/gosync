package agent_test

import (
	"context"
	"errors"
	"path/filepath"
	"syscall"
	"testing"

	"fileshare/internal/agent"
)

func TestLockedFileIsRetriedOnWindows(t *testing.T) {
	url := newServer(t)
	a, b := newReplica(t, url, "mac"), newReplica(t, url, "win")
	a.write("report.docx", "PK v1")
	a.sync()
	b.sync()

	a.write("report.docx", "PK v2")
	a.sync()
	p, _ := syscall.UTF16PtrFromString(filepath.Join(b.repo.Root, "report.docx"))
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.agent.Sync(context.Background())
	syscall.CloseHandle(h)
	if !errors.Is(err, agent.ErrRetryLater) {
		t.Fatalf("expected retryable error while file is locked, got %v", err)
	}
	converge(t, a, b)
	if got, _ := b.read("report.docx"); got != "PK v2" {
		t.Fatalf("update lost after unlock, got %q", got)
	}
}
