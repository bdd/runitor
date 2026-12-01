// Copyright (c) Berk D. Demir and the runitor contributors.
// SPDX-License-Identifier: 0BSD
package main

import (
	"errors"
	"io"
	"os"
	"strconv"
	"testing"

	. "bdd.fi/x/runitor/internal"
)

type recordingPinger struct {
	startErr, resultErr error
	starts, results     int
	code                int
}

func (p *recordingPinger) PingStart(string, PingParams) (*InstanceConfig, error) {
	p.starts++
	return &InstanceConfig{}, p.startErr
}

func (p *recordingPinger) PingSuccess(string, PingParams, io.ReadSeeker) (*InstanceConfig, error) {
	p.results++
	return &InstanceConfig{}, p.resultErr
}

func (p *recordingPinger) PingFail(h string, pp PingParams, b io.ReadSeeker) (*InstanceConfig, error) {
	return p.PingSuccess(h, pp, b)
}

func (p *recordingPinger) PingLog(h string, pp PingParams, b io.ReadSeeker) (*InstanceConfig, error) {
	return p.PingSuccess(h, pp, b)
}

func (p *recordingPinger) PingExitCode(h string, pp PingParams, code int, b io.ReadSeeker) (*InstanceConfig, error) {
	p.code = code
	return p.PingSuccess(h, pp, b)
}

func TestRunCommand(t *testing.T) {
	if os.Getenv("RUNITOR_TEST_COMMAND") != "1" {
		return
	}
	code, err := strconv.Atoi(os.Args[len(os.Args)-1])
	if err != nil {
		os.Exit(99)
	}
	os.Exit(code)
}

func TestRunPingFailures(t *testing.T) {
	t.Setenv("RUNITOR_TEST_COMMAND", "1")
	errPing := errors.New("delivery failed")
	for _, tc := range []struct {
		name                string
		commandCode         int
		startErr, resultErr error
		noStart             bool
		want                int
	}{
		{"success", 0, nil, nil, false, 0},
		{"start failure", 0, errPing, nil, false, 1},
		{"result failure", 0, nil, errPing, false, 1},
		{"both fail", 0, errPing, errPing, false, 1},
		{"command failure", 7, nil, nil, false, 7},
		{"command failure takes precedence", 7, errPing, errPing, false, 7},
		{"no start requested", 0, errPing, nil, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &recordingPinger{startErr: tc.startErr, resultErr: tc.resultErr}
			cfg := RunConfig{NoRunId: true, Quiet: true, Silent: true, NoStartPing: tc.noStart,
				OnSuccess: PingTypeSuccess, OnNonzeroExit: PingTypeExitCode}
			got := Run([]string{os.Args[0], "-test.run=^TestRunCommand$", "--", strconv.Itoa(tc.commandCode)}, cfg, "fixture", p)
			if got != tc.want {
				t.Fatalf("Run()=%d, want %d", got, tc.want)
			}
			if p.results != 1 || p.starts != map[bool]int{false: 1, true: 0}[tc.noStart] {
				t.Fatalf("unexpected ping counts: start=%d, result=%d", p.starts, p.results)
			}
			if tc.commandCode != 0 && p.code != tc.commandCode {
				t.Fatalf("reported command status %d, want %d", p.code, tc.commandCode)
			}
		})
	}
}
