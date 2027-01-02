// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import "time"

// Time abstracts the clock so it can be replaced in tests.
type Time interface {
	Sleep(time.Duration)
	Now() time.Time
}

// RealTime implements Time with the system clock.
type RealTime struct{}

// NewTime creates a RealTime.
func NewTime() *RealTime {
	return &RealTime{}
}

// Now returns the current system time.
func (r *RealTime) Now() time.Time {
	return time.Now()
}

// Sleep pauses for the given duration.
func (r *RealTime) Sleep(t time.Duration) {
	time.Sleep(t)
}

// NewFakeTime creates a FakeTime starting at 2026-01-01 00:00 UTC.
func NewFakeTime() *FakeTime {
	return &FakeTime{
		CurrentTime: time.Date(2026, 01, 01, 0, 0, 0, 0, time.UTC),
	}
}

// FakeTime implements Time with a manually advanced clock for tests.
type FakeTime struct {
	CurrentTime time.Time
}

// Now returns the fake current time.
func (f *FakeTime) Now() time.Time {
	return f.CurrentTime
}

// Sleep advances the fake clock by the given duration without blocking.
func (f *FakeTime) Sleep(t time.Duration) {
	f.CurrentTime = f.CurrentTime.Add(t)
}
