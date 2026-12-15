package protocol

import "fileshare/internal/vclock"

type FileVersion struct {
	Path    string        `json:"path"`
	Hash    string        `json:"hash,omitempty"`
	Size    int64         `json:"size"`
	Version vclock.Vector `json:"version"`
	Deleted bool          `json:"deleted,omitempty"`
	Origin  string        `json:"origin,omitempty"`
	Seq     uint64        `json:"seq,omitempty"`
}

type Status string

const (
	StatusAccepted    Status = "accepted"
	StatusDuplicate   Status = "duplicate"
	StatusStale       Status = "stale"
	StatusConflict    Status = "conflict"
	StatusMissingBlob Status = "missing_blob"
	StatusInvalid     Status = "invalid"
)

type PushRequest struct {
	Replica string        `json:"replica"`
	Changes []FileVersion `json:"changes"`
}

type PushResult struct {
	Path    string       `json:"path"`
	Status  Status       `json:"status"`
	Seq     uint64       `json:"seq,omitempty"`
	Current *FileVersion `json:"current,omitempty"`
	Error   string       `json:"error,omitempty"`
}

type PushResponse struct {
	Results []PushResult `json:"results"`
}

type PullResponse struct {
	Changes []FileVersion `json:"changes"`
	Cursor  uint64        `json:"cursor"`
	More    bool          `json:"more"`
}

type MissingRequest struct {
	Hashes []string `json:"hashes"`
}

type MissingResponse struct {
	Missing []string `json:"missing"`
}
