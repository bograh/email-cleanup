package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var ctx = context.Background()

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s1.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	s2.Close()
}

func TestOpenRestrictsPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v err %v", fi.Mode().Perm(), err)
	}
}

func TestSettings(t *testing.T) {
	s := openTest(t)
	v, err := s.GetSetting(ctx, SettingWindow, "6m")
	if err != nil || v != "6m" {
		t.Fatalf("default: %q, %v", v, err)
	}
	if err := s.SetSetting(ctx, SettingWindow, "3m"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting(ctx, SettingWindow, "1y"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetSetting(ctx, SettingWindow, "6m"); v != "1y" {
		t.Fatalf("got %q", v)
	}
}

func TestTimeSetting(t *testing.T) {
	s := openTest(t)
	got, err := s.GetTimeSetting(ctx, SettingLastSync)
	if err != nil || !got.IsZero() {
		t.Fatalf("unset: %v, %v", got, err)
	}
	now := time.Now().Truncate(time.Second)
	if err := s.SetTimeSetting(ctx, SettingLastSync, now); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetTimeSetting(ctx, SettingLastSync)
	if !got.Equal(now) {
		t.Fatalf("got %v want %v", got, now)
	}
}

func TestToken(t *testing.T) {
	s := openTest(t)
	if _, _, err := s.LoadToken(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.SaveToken(ctx, `{"access_token":"a"}`, "me@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveToken(ctx, `{"access_token":"b"}`, "me@example.com"); err != nil {
		t.Fatal(err)
	}
	tok, email, err := s.LoadToken(ctx)
	if err != nil || tok != `{"access_token":"b"}` || email != "me@example.com" {
		t.Fatalf("got %q %q %v", tok, email, err)
	}
	if err := s.DeleteToken(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LoadToken(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}
