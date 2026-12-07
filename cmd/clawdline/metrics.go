package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/app/workmetrics"
)

const workMetricsUsage = "usage: clawdline metrics work [--days N | --since RFC3339 [--until RFC3339]] [--json] [--port N]"

func usageOrMetricsCommand(args []string) {
	if args[0] == "metrics" {
		os.Exit(runWorkMetrics(args[1:], os.Stdout, os.Stderr, openBroker))
	}
	usageCommand(args[1:])
}

func runWorkMetrics(args []string, stdout, stderr io.Writer, connect func(int) (*broker, error)) int {
	help := cliCopy("entry", "metrics.usage", workMetricsUsage)
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(stdout, help)
		return 0
	}
	if len(args) == 0 || args[0] != "work" {
		fmt.Fprintln(stderr, help)
		return 2
	}
	fs := flag.NewFlagSet("metrics work", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.String("days", "", "")
	fs.String("since", "", "")
	fs.String("until", "", "")
	asJSON := fs.Bool("json", false, "")
	port := fs.Int("port", 0, "")
	if err := fs.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, help)
		return 0
	} else if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, help)
		return 2
	}
	query := url.Values{}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "days", "since", "until":
			query.Set(f.Name, f.Value.String())
		}
	})
	if _, err := workmetrics.ParseWindow(query, time.Now()); err != nil {
		fmt.Fprintln(stderr, cliCopy("entry", "metrics.bad_window", "bad_work_metrics_window: Use positive days or a valid RFC 3339 time range ending at or before now."))
		return 2
	}
	b, err := connect(*port)
	if err != nil {
		return metricsUnavailable(stderr, err)
	}
	a, err := b.request(http.MethodGet, workmetrics.Path, query, nil, "")
	if err != nil {
		return metricsUnavailable(stderr, err)
	}
	if a.Status == http.StatusNotFound || a.Status == http.StatusNotImplemented {
		return metricsUnavailable(stderr, errors.New(cliCopy("entry", "metrics.upgrade", "The running daemon does not expose Bot work metrics.")))
	}
	if !a.ok() {
		return report(stdout, stderr, "metrics work", a)
	}
	var data workmetrics.Report
	if err := json.Unmarshal(a.Body, &data); err != nil {
		return metricsUnavailable(stderr, err)
	}
	if data.ObservedAt.IsZero() || !data.Since.Before(data.Until) {
		return metricsUnavailable(stderr, errors.New(cliCopy("entry", "metrics.invalid_report", "The daemon did not return a work metrics report.")))
	}
	if *asJSON {
		return report(stdout, stderr, "metrics work", a)
	}
	printWorkMetrics(stdout, data)
	return 0
}

func metricsUnavailable(w io.Writer, err error) int {
	fmt.Fprintf(w, "clawdline metrics work: work_metrics_unavailable: %s\n", err)
	return 1
}

func printWorkMetrics(w io.Writer, data workmetrics.Report) {
	fmt.Fprintf(w, cliCopy("entry", "metrics.header", "Bot requests: %d\n%s → %s (end exclusive)\nObserved through %s\n"),
		data.Requests, data.Since.Format(time.RFC3339), data.Until.Format(time.RFC3339), data.ObservedAt.Format(time.RFC3339))
	fmt.Fprintf(w, cliCopy("entry", "metrics.handoffs", "Observed handoffs: %d\n"), data.Handoffs)
	fmt.Fprintf(w, cliCopy("entry", "metrics.interruptions", "Observed interruptions: %d\n"), data.Interruptions)
	fmt.Fprintf(w, cliCopy("entry", "metrics.main", "To main (median): %s\n"), metricsStage(data.Main))
	fmt.Fprintf(w, cliCopy("entry", "metrics.dev", "To local dev (median): %s\n"), metricsStage(data.Dev))
}

func metricsStage(stage workmetrics.Stage) string {
	if stage.MedianSeconds == nil {
		return cliCopy("entry", "metrics.unknown", "unknown (no dated samples)")
	}
	return fmt.Sprintf(cliCopy("entry", "metrics.seconds", "%.1f s (%d samples)"), *stage.MedianSeconds, stage.Samples)
}
