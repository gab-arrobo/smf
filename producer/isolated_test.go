// Copyright (C) 2026 Intel Corporation
// SPDX-License-Identifier: Apache-2.0

package producer

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// isolatedTestEnv names, to a process started by runsIsolated, the test it was started to run.
const isolatedTestEnv = "SMF_ISOLATED_TEST"

const (
	// isolatedTestTimeout is the -test.timeout of a process runsIsolated starts.
	isolatedTestTimeout = 15 * time.Second
	// isolatedProcessDeadline bounds that process if even its own timeout does not end it.
	isolatedProcessDeadline = 20 * time.Second
)

// runsIsolated has a test that can hang run in a process of its own, and reports whether the caller
// is that process, which goes on to run the test's body; the test that started it returns.
//
// It is for a test whose regression is a hang nothing inside the test can end: a goroutine stuck
// holding SMLock, which the cleanups then wait on, or a synctest bubble whose goroutines are blocked
// where its fake clock does not advance. In the test binary that would stall every test after it, or
// panic the package. In a process of its own, the test is killed instead: its own -test.timeout fails
// it first, with every goroutine's stack, and isolatedProcessDeadline bounds the process if even that
// hangs.
func runsIsolated(t *testing.T) bool {
	t.Helper()
	if os.Getenv(isolatedTestEnv) == t.Name() {
		return true
	}
	ctx, cancel := context.WithTimeout(t.Context(), isolatedProcessDeadline)
	defer cancel()
	args := []string{
		"-test.run=^" + regexp.QuoteMeta(t.Name()) + "$", "-test.count=1", "-test.v",
		"-test.timeout=" + isolatedTestTimeout.String(),
		// The processor limit of this run: under -cpu=1,4 the test runs at each, and its process
		// would otherwise run at its default both times.
		"-test.cpu=" + strconv.Itoa(runtime.GOMAXPROCS(0)),
	}
	// Under -cover, a test binary writes its counters to this directory, and on exit merges every
	// file there into the profile. Writing there too, the process's counters are in the profile with
	// this one's: the code only an isolated test covers is not left out of it. The profile itself is
	// written by this process alone. shareCoverDir makes sure there is one to pass.
	if dir := flag.Lookup("test.gocoverdir"); dir != nil && dir.Value.String() != "" {
		args = append(args, "-test.gocoverdir="+dir.Value.String())
	}
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	// Under -race the process would otherwise sleep a second on exit, for late reports; the cleanups
	// have drained the test's goroutines by then, and the second is most of what the process costs.
	cmd.Env = append(os.Environ(), isolatedTestEnv+"="+t.Name(),
		"GORACE="+strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	switch {
	case ctx.Err() != nil:
		t.Fatalf("the test's process was killed after %v, so the test is taken to be stuck:\n%s", isolatedProcessDeadline, out)
	case err != nil:
		t.Fatalf("the test failed in its own process: %v\n%s", err, out)
	case !strings.Contains(string(out), "--- PASS: "+t.Name()+" "):
		// A process that ran no test exits as cleanly as one that passed it.
		t.Fatalf("the test's process did not run it:\n%s", out)
	}
	return false
}

// shareCoverDir gives a coverage run that was given no coverage directory one, so that runsIsolated
// has one to share with the processes it starts. go test always passes one; a binary built with
// -cover and run with only -test.coverprofile is given none, and would merge its counters through a
// directory of its own the processes do not know, leaving out what only they covered.
//
// Called from TestMain before m.Run; the function it returns removes the directory, and is called
// once m.Run has returned, by which time the profile has been written.
func shareCoverDir() (remove func()) {
	flag.Parse()
	dir := flag.Lookup("test.gocoverdir")
	if testing.CoverMode() == "" || dir == nil || dir.Value.String() != "" {
		return func() {}
	}
	shared, err := os.MkdirTemp("", "smf-producer-cover")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating a coverage directory to share with isolated tests: %v\n", err)
		return func() {}
	}
	if err := dir.Value.Set(shared); err != nil {
		fmt.Fprintf(os.Stderr, "setting the coverage directory to share with isolated tests: %v\n", err)
	}
	return func() { _ = os.RemoveAll(shared) }
}
