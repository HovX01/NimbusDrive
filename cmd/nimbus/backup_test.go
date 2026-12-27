package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequestBackup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if r.URL.Path != "/api/v1/backups/telegram/local" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("X-Nimbus-Backup") != "backup-secret" {
			t.Errorf("backup header = %q", r.Header.Get("X-Nimbus-Backup"))
		}

		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprint(w, `{"status":"uploaded","name":"nimbus-db-backup-test.sqlite"}`)
	}))
	defer srv.Close()

	body, err := requestBackup(context.Background(), srv.URL, "backup-secret", false)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"status":"uploaded","name":"nimbus-db-backup-test.sqlite"}` {
		t.Fatalf("body = %s", body)
	}
}

func TestRequestBackupAsync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/backups/telegram/local" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.URL.Query().Get("async") != "1" {
			t.Errorf("async query = %q", r.URL.RawQuery)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprint(w, `{"status":"started","running":true}`)
	}))
	defer srv.Close()

	body, err := requestBackup(context.Background(), srv.URL, "backup-secret", true)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"status":"started","running":true}` {
		t.Fatalf("body = %s", body)
	}
}

func TestRequestBackupSurfacesFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "telegram not authorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	if _, err := requestBackup(context.Background(), srv.URL, "", true); err == nil {
		t.Fatal("expected an error")
	}
}

func TestParseBackupArgs(t *testing.T) {
	wait, err := parseBackupArgs(nil)
	if err != nil || wait {
		t.Fatalf("default = wait %v, err %v", wait, err)
	}
	for _, arg := range []string{"--wait", "-w"} {
		wait, err := parseBackupArgs([]string{arg})
		if err != nil || !wait {
			t.Fatalf("%s = wait %v, err %v", arg, wait, err)
		}
	}
	if _, err := parseBackupArgs([]string{"--unknown"}); err == nil {
		t.Fatal("expected unknown option error")
	}
	if _, err := parseBackupArgs([]string{"--wait", "extra"}); err == nil {
		t.Fatal("expected usage error")
	}
}
