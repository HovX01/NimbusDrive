package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
)

type fakeMaintenance struct {
	domain.MaintenanceRepository
	sizes     []int64
	compacted bool
}

func (f *fakeMaintenance) DatabaseBytes(context.Context) (int64, error) {
	if len(f.sizes) == 0 {
		return 0, nil
	}
	size := f.sizes[0]
	f.sizes = f.sizes[1:]
	return size, nil
}

func (f *fakeMaintenance) Compact(context.Context) error {
	f.compacted = true
	return nil
}

func TestCompactDatabaseReportsReclaimedBytes(t *testing.T) {
	fake := &fakeMaintenance{sizes: []int64{4096, 1024}}
	s := &Server{svc: &app.Services{Maintenance: fake}}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/maintenance/compact", nil)
	rec := httptest.NewRecorder()
	s.compactDatabase(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !fake.compacted {
		t.Fatal("database was not compacted")
	}
	var body struct {
		Status    string `json:"status"`
		Before    int64  `json:"db_bytes_before"`
		After     int64  `json:"db_bytes_after"`
		Reclaimed int64  `json:"reclaimed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "compacted" || body.Before != 4096 || body.After != 1024 || body.Reclaimed != 3072 {
		t.Fatalf("response = %+v", body)
	}
}
