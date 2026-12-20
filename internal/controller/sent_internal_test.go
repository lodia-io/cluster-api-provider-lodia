// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"fmt"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func clockedMemory(now *time.Time) *memory {
	return &memory{now: func() time.Time { return *now }}
}

func TestAWriteIsKnownOnlyForTheStateItWasMadeFrom(t *testing.T) {
	now := time.Now()
	m := clockedMemory(&now)
	if m.known("Secret/ns/a", "one") {
		t.Error("an empty memory knows a write")
	}
	m.remember("Secret/ns/a", "one")
	if !m.known("Secret/ns/a", "one") {
		t.Error("the write just made is not known")
	}
	if m.known("Secret/ns/a", "two") {
		t.Error("another state is known")
	}
	if m.known("Secret/ns/b", "one") {
		t.Error("another object is known")
	}
	m.forget("Secret/ns/a")
	if m.known("Secret/ns/a", "one") {
		t.Error("a forgotten write is known")
	}
}

func TestAWriteIsMadeAgainWhenTheTimeIsUpAndAHitDoesNotRenewIt(t *testing.T) {
	now := time.Now()
	m := clockedMemory(&now)
	m.remember("k", "state")

	now = now.Add(sentFor - time.Second)
	if !m.known("k", "state") {
		t.Fatal("the write is not known just before its time is up")
	}
	now = now.Add(2 * time.Second)
	if m.known("k", "state") {
		t.Error("the write is known after its time is up, though it was asked about before")
	}
}

func TestTheMemoryHoldsOnlyTheWritesOfTheLastWhile(t *testing.T) {
	now := time.Now()
	m := clockedMemory(&now)
	for i := range 100 {
		m.remember(fmt.Sprint("gone-", i), "state")
	}
	now = now.Add(sentFor + sweepEvery)
	m.remember("kept", "state")
	if len(m.entries) != 1 {
		t.Errorf("%d entries, want the one just made", len(m.entries))
	}
}

func TestTheZeroMemoryWorks(t *testing.T) {
	var m memory
	m.forget("k")
	if m.known("k", "state") {
		t.Error("the zero memory knows a write")
	}
	m.remember("k", "state")
	if !m.known("k", "state") {
		t.Error("the zero memory forgot a write at once")
	}
}

func TestTheFingerprintSeesTheFieldsAndNotTheUID(t *testing.T) {
	object := func(version, uid string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"version": version}}}
		u.SetName("a")
		if uid != "" {
			u.SetUID(types.UID(uid))
		}
		return u
	}
	first, err := fingerprint(object("v1", ""))
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := fingerprint(object("v1", "")); again != first {
		t.Error("the same object has two fingerprints")
	}
	if withUID, _ := fingerprint(object("v1", "7")); withUID != first {
		t.Error("the UID changes the fingerprint")
	}
	if other, _ := fingerprint(object("v2", "")); other == first {
		t.Error("a changed field leaves the fingerprint")
	}
}
