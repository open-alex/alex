package main

import (
	"context"
	"errors"
	"testing"
)

func TestBootoutMustWaitForRemovalBeforeBootstrap(t *testing.T) {
	installed := true
	stopping := false
	polls, changes := 0, 0
	loaded := func(context.Context) (bool, error) {
		if stopping {
			polls++
			if polls >= 3 {
				installed = false
				stopping = false
			}
		}
		return installed, nil
	}
	if err := awaitServiceChange(t.Context(), false, loaded, func(context.Context) error { changes++; stopping = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if installed || polls < 3 {
		t.Fatal("old service was still visible during the switch")
	}
	if err := awaitServiceChange(t.Context(), true, loaded, func(context.Context) error { changes++; installed = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if !installed || changes != 2 {
		t.Fatal("bootstrap was skipped")
	}
	if err := awaitServiceChange(t.Context(), true, loaded, func(context.Context) error { changes++; return nil }); err != nil || changes != 2 {
		t.Fatal("duplicate bootstrap")
	}
}
func TestServiceStateQueryFailureIsNotAnUnloadedLabel(t *testing.T) {
	denied := errors.New("no access")
	for _, up := range []bool{true, false} {
		err := awaitServiceChange(t.Context(), up, func(context.Context) (bool, error) { return false, denied }, func(context.Context) error { t.Fatal("changed state after failed query"); return nil })
		if !errors.Is(err, denied) {
			t.Fatal("query error lost")
		}
	}
}
