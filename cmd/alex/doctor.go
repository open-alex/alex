package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

const (
	// doctorQueryLimit bounds offline diagnostic list queries for matters and open gates.
	doctorQueryLimit = 1000
	// doctorProbeTimeout caps local harness binary discovery during offline diagnostics.
	doctorProbeTimeout = 5 * time.Second
	// bytesPerGiB converts raw byte counts to gibibytes for human-readable disk reporting.
	bytesPerGiB = 1024 * 1024 * 1024

	sqliteStatusOK  = "ok"
	diskFreeUnknown = "unknown"
)

type doctorReport struct {
	HubID              string   `json:"hub_id"`
	BasePath           string   `json:"base_path"`
	SQLiteQuickCheck   string   `json:"sqlite_quick_check"`
	DiskFree           string   `json:"disk_free"`
	DiskFreeBytes      *int64   `json:"disk_free_bytes"`
	Nodes              int      `json:"nodes"`
	Matters            int      `json:"matters"`
	OpenGates          int      `json:"open_gates"`
	OutcomeUnknownRuns int      `json:"outcome_unknown_runs"`
	DeadLetterOutbox   int64    `json:"dead_letter_outbox"`
	DeadLetterTimers   int64    `json:"dead_letter_timers"`
	BrainDocs          int      `json:"brain_docs"`
	LocalHarnesses     []string `json:"local_harnesses"`
	ScheduledTimers    int64    `json:"scheduled_timers"`
	OverdueTimers      int64    `json:"overdue_timers"`
}

func newDoctorCmd(homeOverride *string) *cobra.Command {
	var (
		hubID      string
		jsonOutput bool
		preflight  bool
	)
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Run offline health diagnostics on an Alex Hub instance",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if preflight {
				return runPreflight(cmd.OutOrStdout(), jsonOutput)
			}
			report, err := collectDoctorReport(cmd.Context(), *homeOverride, hubID)
			if err != nil {
				return err
			}
			return writeDoctorReport(cmd.OutOrStdout(), report, jsonOutput)
		},
	}
	cmd.AddCommand(newProfileRepairCmd(homeOverride))
	cmd.Flags().StringVar(&hubID, "hub-id", fsroot.DefaultHubID, "Hub instance ID")
	cmd.Flags().BoolVar(&preflight, "preflight", false, "Check the embedded Web UI and local tool availability without initializing a Hub or running tools")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print health diagnostics as JSON")
	return cmd
}

func collectDoctorReport(ctx context.Context, homeOverride, hubID string) (_ doctorReport, retErr error) {
	home, err := fsroot.ResolveHome(homeOverride)
	if err != nil {
		return doctorReport{}, err
	}
	hubRoot, err := home.OpenHub(hubID, false)
	if err != nil {
		return doctorReport{}, err
	}
	defer func() { retErr = errors.Join(retErr, hubRoot.Close()) }()

	st, err := sqlite.Open(ctx, hubRoot.DBPath(), obs.NewMetrics())
	if err != nil {
		return doctorReport{}, err
	}
	defer func() { retErr = errors.Join(retErr, st.Close()) }()

	if err := st.QuickCheck(ctx); err != nil {
		return doctorReport{}, fmt.Errorf("sqlite quick_check failed: %w", err)
	}

	scope := domain.DefaultAuthScope()
	nodes, err := st.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return doctorReport{}, fmt.Errorf("list nodes: %w", err)
	}
	matters, err := st.Matters().ListMatters(ctx, scope, domain.MatterFilter{Limit: doctorQueryLimit})
	if err != nil {
		return doctorReport{}, fmt.Errorf("list matters: %w", err)
	}
	deadLetters, err := st.Outbox().CountDeadLetters(ctx, scope)
	if err != nil {
		return doctorReport{}, fmt.Errorf("count dead-letter outbox: %w", err)
	}
	deadLetterTimers, err := st.Outbox().CountDeadLetterTimers(ctx, scope)
	if err != nil {
		return doctorReport{}, fmt.Errorf("count dead-letter timers: %w", err)
	}
	unknownRuns, err := st.Runs().ListRunsByStates(ctx, scope, []domain.RunState{domain.RunStateOutcomeUnknown})
	if err != nil {
		return doctorReport{}, fmt.Errorf("list outcome_unknown runs: %w", err)
	}
	openGates, err := st.Gates().ListOpenGates(ctx, scope, "", doctorQueryLimit)
	if err != nil {
		return doctorReport{}, fmt.Errorf("list open gates: %w", err)
	}
	scheduledTimers, overdueTimers, err := st.CountScheduledTimers(ctx, scope, time.Now())
	if err != nil {
		return doctorReport{}, fmt.Errorf("count scheduled timers: %w", err)
	}

	diskFreeStr := diskFreeUnknown
	var diskFreePtr *int64
	if diskFree, diskErr := node.DiskFreeBytes(hubRoot.BasePath); diskErr == nil {
		diskFreeStr = fmt.Sprintf("%.2fGiB", float64(diskFree)/float64(bytesPerGiB))
		diskFreePtr = &diskFree
	}

	brainCount := 0
	docs, brainErr := fsroot.NewBrainStore(hubRoot).ListDocs(ctx, scope, "", domain.VisibilityPrivate)
	if brainErr != nil && !errors.Is(brainErr, os.ErrNotExist) {
		return doctorReport{}, fmt.Errorf("list brain docs: %w", brainErr)
	}
	if brainErr == nil {
		brainCount = len(docs)
	}

	probeCtx, cancelProbe := context.WithTimeout(ctx, doctorProbeTimeout)
	defer cancelProbe()
	discovered := driver.DiscoverAvailableDrivers(probeCtx, driver.DefaultProfiles(), nil, nil)
	harnesses := make([]string, 0, len(discovered))
	for id := range discovered {
		harnesses = append(harnesses, id)
	}
	slices.Sort(harnesses)

	return doctorReport{
		HubID:              hubRoot.HubID,
		BasePath:           hubRoot.BasePath,
		SQLiteQuickCheck:   sqliteStatusOK,
		DiskFree:           diskFreeStr,
		DiskFreeBytes:      diskFreePtr,
		Nodes:              len(nodes),
		Matters:            len(matters),
		OpenGates:          len(openGates),
		OutcomeUnknownRuns: len(unknownRuns),
		DeadLetterOutbox:   deadLetters,
		DeadLetterTimers:   deadLetterTimers,
		BrainDocs:          brainCount,
		LocalHarnesses:     harnesses,
		ScheduledTimers:    scheduledTimers,
		OverdueTimers:      overdueTimers,
	}, nil
}

func writeDoctorReport(out io.Writer, report doctorReport, jsonOutput bool) error {
	if report.LocalHarnesses == nil {
		report.LocalHarnesses = []string{}
	} else {
		report.LocalHarnesses = slices.Clone(report.LocalHarnesses)
		slices.Sort(report.LocalHarnesses)
	}
	if jsonOutput {
		data, err := json.Marshal(report)
		if err != nil {
			return fmt.Errorf("encode doctor report: %w", err)
		}
		_, err = fmt.Fprintf(out, "%s\n", data)
		return err
	}
	_, err := fmt.Fprintf(out,
		"hub_id=%s\nbase_path=%s\nsqlite_quick_check=%s\ndisk_free=%s\nnodes=%d\nmatters=%d\nopen_gates=%d\noutcome_unknown_runs=%d\ndead_letter_outbox=%d\nbrain_docs=%d\nlocal_harnesses=%s\nscheduled_timers=%d\noverdue_timers=%d\ndead_letter_timers=%d\n",
		report.HubID,
		report.BasePath,
		report.SQLiteQuickCheck,
		report.DiskFree,
		report.Nodes,
		report.Matters,
		report.OpenGates,
		report.OutcomeUnknownRuns,
		report.DeadLetterOutbox,
		report.BrainDocs,
		strings.Join(report.LocalHarnesses, ","),
		report.ScheduledTimers,
		report.OverdueTimers,
		report.DeadLetterTimers,
	)
	return err
}
