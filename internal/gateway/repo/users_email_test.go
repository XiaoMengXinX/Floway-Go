package repo

import (
	"strings"
	"testing"
)

func TestConcurrentEmailOwnership(t *testing.T) {
	ctx := t.Context()
	users := New(openMigrated(t), Options{}).Users
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		email := "ada@example.org"
		_, err := users.CreateNewUser(ctx, User{Username: "first", Email: &email, CreatedAt: "2026-01-01"})
		results <- err
	}()
	go func() {
		<-start
		email := "ADA@example.org"
		results <- users.Save(ctx, &User{ID: 9, Username: "second", Email: &email, CreatedAt: "2026-01-01"})
	}()
	close(start)
	conflicts := 0
	for range 2 {
		if err := <-results; err != nil {
			if !strings.Contains(err.Error(), "UNIQUE constraint failed: users.email") {
				t.Fatal(err)
			}
			conflicts++
		}
	}
	if conflicts != 1 {
		t.Fatalf("got %d email conflicts, want 1", conflicts)
	}
	owner, err := users.FindByEmail(ctx, "Ada@Example.org")
	if err != nil || owner == nil {
		t.Fatalf("owner = %v, error = %v", owner, err)
	}
}
