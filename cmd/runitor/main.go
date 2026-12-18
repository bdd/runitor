// Copyright (c) Berk D. Demir and the runitor contributors.
// SPDX-License-Identifier: 0BSD
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
	"uuid"

	. "bdd.fi/x/runitor/internal" //lint:ignore ST1001 internal
)

// RunConfig sets the behavior of a run.
type RunConfig struct {
	Quiet                   bool     // No cmd stdout
	Silent                  bool     // No cmd stdout or stderr
	NoStartPing             bool     // Don't send Start ping
	NoOutputInPing          bool     // Don't send command std{out, err} with Success and Failure pings
	NoRunId                 bool     // Don't generate and send a run id per run in pings
	Create                  bool     // Create a new check if slug is not found in the project
	PingBodyLimitIsExplicit bool     // Explicit limit via flags
	PingBodyLimit           uint     // Truncate ping body to last N bytes
	OnSuccess               PingType // Ping type to send when command exits successfully
	OnNonzeroExit           PingType // Ping type to send when command exits with a nonzero code
	OnExecFail              PingType // Ping type to send when runitor cannot execute the command
}

// Globals used for building help and identification strings.

// Name is the name of this command.
const Name string = "runitor"

// Homepage is the URL to the canonical website describing this command.
const Homepage string = "https://bdd.fi/x/runitor"

// Version is the version string that gets overridden at link time by the
// release build scripts.
//
// If the binary was build with `go install`, main module's version will be set
// as the value of this variable.
var Version string = ""

func releaseVersion() string {
	if len(Version) == 0 {
		if bi, ok := debug.ReadBuildInfo(); ok {
			Version = bi.Main.Version
		}
	}

	return Version
}

type handleParams struct {
	uuid, slug, pingKey string
}

type handleType int

const (
	UUIDHandle handleType = iota
	KeyAndSlugHandle
)

// Handle composes the final check handle string to be used in the API URL
// based on precedence or returns an error if a coexisting parameter isn't
// passed.
func (c *handleParams) Handle() (handle string, htype handleType, err error) {
	gotUUID, gotSlug, gotPingKey := len(c.uuid) > 0, len(c.slug) > 0, len(c.pingKey) > 0

	switch {
	case gotUUID:
		handle = c.uuid
		htype = UUIDHandle
	case gotSlug && gotPingKey:
		handle = c.pingKey + "/" + c.slug
		htype = KeyAndSlugHandle
	case gotSlug:
		err = errors.New("must also pass ping key either with '-ping-key PK' or PING_KEY environment variable")
	case gotPingKey:
		err = errors.New("must also pass check slug with '-slug SL' or CHECK_SLUG environment variable")
	default:
		err = errors.New("must pass either a check UUID or check slug along with project ping key")
	}

	return
}

// FromFlagOrEnv is a helper to return flg if it isn't an empty string or look
// up the environment variables in envvar and return the first set one with
// non-empty value.
//
// If the flag or environment value starts with 'file:' file at the path after
// this prefix is read, discarding all whitespace. This is a safer alternative
// to passing secrets via environment variables.
//
// Returns an empty string it no flag was empty and no usable env var was set.
func FromFlagOrEnv(flg string, envvars []string) string {
	const filePrefix = "file:"
	var fromFile string

	if len(flg) > 0 {
		if strings.HasPrefix(flg, filePrefix) {
			fromFile = flg[len(filePrefix):]
			goto ReadFromFile
		}
		return flg
	}

	for _, env := range envvars {
		val, ok := os.LookupEnv(env)
		if ok && len(val) > 0 {
			if strings.HasPrefix(val, filePrefix) {
				fromFile = val[len(filePrefix):]
				goto ReadFromFile
			}

			return val
		}
	}

	return "" // not passed as a flag or environment variable

ReadFromFile:
	bytes, err := os.ReadFile(fromFile)
	if err != nil {
		log.Fatal(err)
	}

	if len(bytes) == 0 {
		log.Fatalf("%s is empty", fromFile)
	}

	return strings.TrimSpace(string(bytes))
}

func main() {
	apiURL := flag.String("api-url", DefaultBaseURL, "API URL (env: $HC_API_URL)")
	apiRetries := flag.Uint("api-retries", DefaultRetries, "Number of times an API request will be retried if it fails with a transient error")
	apiTimeout := flag.Duration("api-timeout", DefaultTimeout, "Client timeout per request")
	pingKey := flag.String("ping-key", "", "Ping Key (env: $PING_KEY). Use 'file:' prefix for indirection")
	slug := flag.String("slug", "", "Slug of check (env: $CHECK_SLUG). Requires a ping key. Use 'file:' prefix for indirection")
	create := flag.Bool("create", false, "Create a new check if passed slug is not found in the project")
	uuid := flag.String("uuid", "", "UUID of check (env: $CHECK_UUID). Use 'file:' prefix for indirection")
	every := flag.Duration("every", 0, "If non-zero, periodically run command at specified interval")
	at := flag.String("at", "", "Cron expression to run command at specified time (e.g. \"*/5 * * * *\")")
	quiet := flag.Bool("quiet", false, "Don't capture command's stdout")
	silent := flag.Bool("silent", false, "Don't capture command's stdout or stderr")
	onSuccess := pingTypeFlag("on-success", PingTypeSuccess, "Ping type to send when command exits successfully")
	onNonzeroExit := pingTypeFlag("on-nonzero-exit", PingTypeExitCode, "Ping type to send when command exits with a nonzero code")
	onExecFail := pingTypeFlag("on-exec-fail", PingTypeFail, "Ping type to send when runitor cannot execute the command")
	noStartPing := flag.Bool("no-start-ping", false, "Don't send start ping")
	noOutputInPing := flag.Bool("no-output-in-ping", false, "Don't send command's output in pings")
	noRunId := flag.Bool("no-run-id", false, "Don't generate and send a run id per run in pings")
	pidfile := flag.String("pidfile", "", "Path to a PID file that prevents concurrent runitor instances from running simultaneously")
	pingBodyLimit := flag.Uint("ping-body-limit", 10_000, "If non-zero, truncate the ping body to its last N bytes, including a truncation notice.")
	version := flag.Bool("version", false, "Show version")

	reqHeaders := make(map[string]string)
	flag.Func("req-header", "Additional request header as \"key: value\" string", func(s string) error {
		kv := strings.SplitN(s, ":", 2)
		if len(kv) != 2 {
			return errors.New("header not in 'key: value' format")
		}

		reqHeaders[kv[0]] = kv[1]

		return nil
	})

	flag.Parse()

	if *version {
		fmt.Println(Name, releaseVersion())
		os.Exit(0)
	}

	if *every != 0 && *at != "" {
		log.Fatal("-every and -at flags are mutually exclusive")
	}

	ch := &handleParams{
		uuid:    FromFlagOrEnv(*uuid, []string{"CHECK_UUID"}),
		slug:    FromFlagOrEnv(*slug, []string{"CHECK_SLUG"}),
		pingKey: FromFlagOrEnv(*pingKey, []string{"PING_KEY", "HC_PING_KEY"}),
	}

	handle, htype, err := ch.Handle()
	if err != nil {
		log.Fatal(err)
	}

	if *create && htype != KeyAndSlugHandle {
		log.Fatal("-create flag can be used only when passing a handle with ping key and slug")
	}

	// api-url flag vs HC_API_URL env var vs default value.
	//
	// The reason we cannot use FromFlagOrEnv() here is because we set a
	// non-empty string default value for -api-url flag. We need to figure
	// out if we're explicitly passed a flag or not to decide if we should
	// read the alternate HC_API_URL environment variable.
	urlFromArgs := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "api-url" {
			urlFromArgs = true
		}
	})

	if !urlFromArgs {
		if v, ok := os.LookupEnv("HC_API_URL"); ok && len(v) > 0 {
			apiURL = &v
		}
	}

	pingBodyLimitFromArgs := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "ping-body-limit" {
			pingBodyLimitFromArgs = true
		}
	})

	if flag.NArg() < 1 {
		log.Fatal("missing command")
	}

	retries := max(0, *apiRetries) // has to be >= 0

	cmd := flag.Args()
	// Acquire user-provided pidfile so concurrent invocations skip execution.
	var pf *Pidfile
	if *pidfile != "" {
		pf, err = acquirePidfile(*pidfile)
		if err != nil {
			if errors.Is(err, errPidfileBusy) {
				if pid := readPidfile(*pidfile); pid != 0 {
					log.Printf("pidfile %s held by pid %d; exiting", *pidfile, pid)
				} else {
					log.Printf("pidfile %s held by another instance; exiting", *pidfile)
				}
				os.Exit(0)
			}
			log.Fatal(err)
		}
		setupSignalHandler(pf)
	}

	client := &APIClient{
		BaseURL: *apiURL,
		Retries: retries,
		Client: &http.Client{
			Transport: NewDefaultTransportWithResumption(),
			Timeout:   *apiTimeout,
		},
		UserAgent:  fmt.Sprintf("%s/%s (%s-%s; +%s)", Name, releaseVersion(), runtime.GOOS, runtime.GOARCH, Homepage),
		ReqHeaders: reqHeaders,
	}

	cfg := RunConfig{
		Quiet:                   *quiet || *silent,
		Silent:                  *silent,
		NoStartPing:             *noStartPing,
		NoOutputInPing:          *noOutputInPing,
		NoRunId:                 *noRunId,
		Create:                  *create,
		PingBodyLimitIsExplicit: pingBodyLimitFromArgs,
		PingBodyLimit:           *pingBodyLimit,
		OnSuccess:               *onSuccess,
		OnNonzeroExit:           *onNonzeroExit,
		OnExecFail:              *onExecFail,
	}

	// Save this invocation so we don't repeat ourselves.
	task := func() int {
		return Run(cmd, cfg, handle, client)
	}

	// One-shot mode. Exit with command's exit code.
	if *every == 0 && *at == "" {
		exitCode := task()
		pf.Release()
		os.Exit(exitCode)
	}

	runNow := make(chan os.Signal, 1)
	signal.Notify(runNow, syscall.SIGALRM)

	// Task scheduler mode. Run the command periodically.
	if *every != 0 {
		task()
		ticker := time.NewTicker(*every)
		for {
			select {
			case <-ticker.C:
				task()

			case <-runNow:
				ticker.Reset(*every)
				task()
			}
		}
	}

	if *at != "" {
		schedule, err := ParseCron(*at)
		if err != nil {
			log.Fatalf("invalid cron expression: %v", err)
		}

		for {
			now := time.Now()
			next := schedule.Next(now)
			if next.IsZero() {
				log.Fatal("no next execution time found")
			}

			// We sleep until the next scheduled time.
			timer := time.NewTimer(time.Until(next))

			select {
			case <-timer.C:
				task()
			case <-runNow:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				task()
			}
		}
	}
}

// Run function runs the cmd line, tees its output to terminal & ping body as
// configured in cfg and pings the monitoring API to signal start, and then
// success or failure of execution. Returns the exit code from the ran command
// unless execution or ping delivery has failed, in which case 1 is returned.
// A nonzero command exit code takes precedence over a ping delivery failure.
func Run(cmd []string, cfg RunConfig, handle string, p Pinger) int {
	var (
		params     PingParams
		err        error
		pingFailed bool
	)

	if !cfg.NoRunId {
		params.RunId = uuid.NewV7().String()
	}

	if cfg.Create {
		params.Create = true
	}

	if !cfg.NoStartPing {
		icfg, err := p.PingStart(handle, params)
		if err != nil {
			log.Print("Ping(start): ", err)
			pingFailed = true
		} else if instanceLimit, ok := icfg.PingBodyLimit.Get(); ok {
			if cfg.PingBodyLimitIsExplicit {
				// Command line flag `-ping-body-limit` was used and
				// the service instance returned a `Ping-Body-Limit` header.
				// Pick the smaller value.
				cfg.PingBodyLimit = min(cfg.PingBodyLimit, instanceLimit)
			} else {
				// Let the instance override the runitor default up to 10MB.
				//
				// TODO(bdd):
				// We impose this limit for now because current
				// ring buffer implementation tries to eagerly
				// allocate a zero filled array at this
				// capacity.
				cfg.PingBodyLimit = min(instanceLimit, 10_000_000)
			}
		}
	}

	var bw io.Writer
	if cfg.PingBodyLimit > 0 {
		bw = NewRingBuffer(int(cfg.PingBodyLimit))
	} else {
		bw = new(bytes.Buffer)
	}

	var mw io.Writer
	if cfg.NoOutputInPing {
		mw = io.MultiWriter(os.Stdout)
	} else {
		mw = io.MultiWriter(os.Stdout, bw)
	}

	// WARNING:
	// cmdStdout and cmdStderr either need to be the same Writer or either
	// of them nil. With two different writers the order of stdout and
	// stderr writes cannot be preserved.
	var cmdStdout, cmdStderr io.Writer
	if !cfg.Quiet {
		cmdStdout = mw
	}
	if !cfg.Silent {
		cmdStderr = mw
	}

	exitCode, err := Exec(cmd, cmdStdout, cmdStderr)
	var ping PingType
	switch {
	case exitCode == 0 && err == nil:
		ping = cfg.OnSuccess

	case exitCode > 0 && err != nil:
		// Successfully executed the command.
		// Command exited with nonzero code.
		fmt.Fprintf(bw, "\n[%s] %v", Name, err)
		ping = cfg.OnNonzeroExit

	case exitCode == -1 && err != nil:
		// Could not execute the command.
		// Write to host stderr and the ping body.
		w := io.MultiWriter(os.Stderr, bw)
		fmt.Fprintf(w, "[%s] %v\n", Name, err)
		ping = cfg.OnExecFail
		exitCode = 1
	}

	var body io.ReadSeeker
	switch b := bw.(type) {
	case *bytes.Buffer:
		body = bytes.NewReader(b.Bytes())
	case *RingBuffer:
		if b.Wrapped() {
			truncationMsg := "\n[%s] Output truncated from %s to last %s bytes."
			written := toSI(b.Written())
			// Measure the message length using a representative placeholder for the SI byte count.
			msgLen := len(fmt.Sprintf(truncationMsg, Name, written, "9.99K"))
			retained := toSI(max(0, b.Cap()-msgLen))
			fmt.Fprintf(bw, truncationMsg, Name, written, retained)
		}
		body = b
	default:
		// This should never happen. But instead of panic()ing, try to
		// salvage the reporting by dropping the unknown buffer type
		// and creating a simple byte buffer so we can report something
		// to the healthchecks server.
		var bb bytes.Buffer
		w := io.MultiWriter(os.Stderr, &bb)
		fmt.Fprintf(w, "[%s] BUG: Output lost due to unknown ping body type: %T\n", Name, b)
		body = bytes.NewReader(bb.Bytes())
	}

	switch ping {
	case PingTypeSuccess:
		_, err = p.PingSuccess(handle, params, body)
	case PingTypeFail:
		_, err = p.PingFail(handle, params, body)
	case PingTypeLog:
		_, err = p.PingLog(handle, params, body)
	default:
		// A safe default: PingExitCode
		// It's too late error out here.
		// Command got executed. We need to deliver a ping.
		_, err = p.PingExitCode(handle, params, exitCode, body)
	}

	if err != nil {
		log.Printf("Ping(%s): %v\n", ping.String(), err)
		pingFailed = true
	}
	if pingFailed && exitCode == 0 {
		return 1
	}

	return exitCode
}

// Exec function executes cmd[0] with parameters cmd[1:] and redirects its stdout & stderr to passed
// writers of corresponding parameter names.
func Exec(cmd []string, stdout, stderr io.Writer) (exitCode int, err error) {
	c := exec.Command(cmd[0], cmd[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, stdout, stderr

	err = c.Run()
	exitCode = c.ProcessState.ExitCode()

	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && exitCode == -1 {
			// Killed with a signal.
			exitCode = 1
			err = fmt.Errorf("%w", ee)
			return
		}
	}

	// On Windows applications can use any 32-bit integer as the exit code.
	// Healthchecks.io API only allows [0-255].
	// So we clamp it.
	if runtime.GOOS == "windows" && exitCode > 255 {
		exitCode = 1 // ¯\_(ツ)_/¯
	}

	return
}

func toSI(n int) string {
	units := []string{"", "K", "M"}
	val := float64(n)
	i := 0

	for val >= 1e3 && i < len(units)-1 {
		val /= 1e3
		i++
	}

	s := fmt.Sprintf("%.2f", val)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")

	return s + units[i]
}
