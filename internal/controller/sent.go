// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	sentFor    = 30 * time.Minute
	sweepEvery = time.Minute
)

// A state that was remembered is trusted for sentFor and not renewed by a hit, so that a write is made again at least that often.
type memory struct {
	mu      sync.Mutex
	entries map[string]entry
	swept   time.Time
	now     func() time.Time
}

type entry struct {
	state string
	until time.Time
}

func (m *memory) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *memory) known(key, state string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[key]
	return ok && e.state == state && m.clock().Before(e.until)
}

func (m *memory) remember(key, state string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	if now.Sub(m.swept) >= sweepEvery {
		for k, e := range m.entries {
			if !now.Before(e.until) {
				delete(m.entries, k)
			}
		}
		m.swept = now
	}
	if m.entries == nil {
		m.entries = map[string]entry{}
	}
	m.entries[key] = entry{state: state, until: now.Add(sentFor)}
}

func (m *memory) forget(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, key)
}

// The UID is left out: the pass that creates an object has none to hash, and the next pass has.
func fingerprint(u *unstructured.Unstructured) (string, error) {
	c := u.DeepCopy()
	unstructured.RemoveNestedField(c.Object, "metadata", "uid")
	b, err := json.Marshal(c.Object)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
