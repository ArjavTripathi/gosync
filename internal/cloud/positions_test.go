package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"fileshare/internal/hlc"
	"fileshare/internal/reading"
)

func now(node string, offsetMs int64) hlc.Timestamp {
	return hlc.Timestamp{Wall: time.Now().UnixMilli() + offsetMs, Node: node}
}

func TestUpdatePositionPrompt(t *testing.T) {
	ctx := context.Background()
	for name, store := range stores(t) {
		t.Run(name, func(t *testing.T) {
			svc, _ := newService(t, store)
			ch := svc.Hub().Subscribe()
			phone := reading.Update{Position: reading.Position{Path: "b.pdf", Page: 50, Pages: 300, Device: "iPhone", Clock: now("phone", -5000)}}
			res, err := svc.UpdatePosition(ctx, phone)
			if err != nil || res.Status != reading.Accepted {
				t.Fatalf("first: %v %v", res.Status, err)
			}
			select {
			case ev := <-ch:
				if ev.Name != "position" {
					t.Fatalf("unexpected event %v", ev)
				}
			default:
				t.Fatal("no position event published")
			}

			laptop := reading.Update{Position: reading.Position{Path: "b.pdf", Page: 20, Pages: 300, Device: "laptop", Clock: now("laptop", 0)}}
			res, _ = svc.UpdatePosition(ctx, laptop)
			if res.Status != reading.Conflict || res.Current.Page != 50 {
				t.Fatalf("expected conflict showing page 50, got %+v", res)
			}

			base := res.Current.Clock
			laptop.Base = &base
			laptop.Clock = now("laptop", 10)
			res, _ = svc.UpdatePosition(ctx, laptop)
			if res.Status != reading.Accepted {
				t.Fatalf("stay after prompt should be accepted, got %s", res.Status)
			}
			got, _, _ := svc.GetPosition(ctx, "b.pdf")
			if got.Page != 20 || got.Device != "laptop" {
				t.Fatalf("stored = %+v", got)
			}
		})
	}
}

func TestUpdatePositionPolicies(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		policy   reading.Policy
		wantPage int
		status   reading.Outcome
	}{
		{reading.PolicyLWW, 20, reading.Accepted},
		{reading.PolicyFurthest, 50, reading.Kept},
	}
	for _, tt := range tests {
		t.Run(string(tt.policy), func(t *testing.T) {
			svc, _ := newService(t, NewMemStore())
			svc.SetPositionPolicy(tt.policy)
			svc.UpdatePosition(ctx, reading.Update{Position: reading.Position{Path: "b.pdf", Page: 50, Clock: now("phone", -5000)}})
			res, err := svc.UpdatePosition(ctx, reading.Update{Position: reading.Position{Path: "b.pdf", Page: 20, Clock: now("laptop", 0)}})
			if err != nil || res.Status != tt.status {
				t.Fatalf("status %v err %v", res.Status, err)
			}
			got, _, _ := svc.GetPosition(ctx, "b.pdf")
			if got.Page != tt.wantPage {
				t.Fatalf("stored page %d, want %d", got.Page, tt.wantPage)
			}
		})
	}
}

func TestPositionHTTP(t *testing.T) {
	svc, _ := newService(t, NewMemStore())
	srv := httptest.NewServer(NewHandler(svc, ""))
	defer srv.Close()

	put := func(body any) (*http.Response, PositionResult) {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPut, srv.URL+"/v1/positions/papers/My%20Book.pdf", bytes.NewReader(b))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var r PositionResult
		json.NewDecoder(resp.Body).Decode(&r)
		return resp, r
	}
	resp, r := put(map[string]any{"page": 7, "pages": 10, "offset": 0.5, "device": "iPhone", "hlc": now("p", 0)})
	if resp.StatusCode != 200 || r.Status != reading.Accepted {
		t.Fatalf("put: %d %+v", resp.StatusCode, r)
	}
	resp, _ = put(map[string]any{"page": 70, "pages": 10, "hlc": now("p", 1)})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("page beyond document should be rejected, got %d", resp.StatusCode)
	}
	resp, _ = put(map[string]any{"page": 1, "hlc": now("p", int64(3*time.Hour/time.Millisecond))})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("clock far in the future should be rejected, got %d", resp.StatusCode)
	}
	g, err := http.Get(srv.URL + "/v1/positions/papers/My%20Book.pdf")
	if err != nil {
		t.Fatal(err)
	}
	var p reading.Position
	json.NewDecoder(g.Body).Decode(&p)
	g.Body.Close()
	if p.Page != 7 || p.Path != "papers/My Book.pdf" {
		t.Fatalf("get = %+v", p)
	}
	for _, path := range []string{"/view/papers/My%20Book.pdf", "/static/viewer.js", "/static/pdfjs/pdf.min.mjs", "/"} {
		r, err := http.Get(srv.URL + path)
		if err != nil || r.StatusCode != 200 {
			t.Fatalf("GET %s: %v %v", path, err, r.StatusCode)
		}
		if path == "/static/pdfjs/pdf.min.mjs" && r.Header.Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Fatalf("module served as %q", r.Header.Get("Content-Type"))
		}
		r.Body.Close()
	}
}
