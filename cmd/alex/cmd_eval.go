package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/eval"
)

func runEvalCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: alex eval <run|compare>")
	}
	switch args[0] {
	case "run":
		fs := flag.NewFlagSet("eval run", flag.ContinueOnError)
		suite := fs.String("suite", "evals/suite_v1.yaml", "path to eval suite YAML")
		out := fs.String("out", "evals/results/candidate.json", "output report JSON path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		rep, err := eval.RunSuite(ctx, *suite, eval.FaultInjection{})
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
			return err
		}
		b, _ := json.MarshalIndent(rep, "", "  ")
		if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
			return err
		}
		if cfg.JSONOut {
			fmt.Println(string(b))
			return nil
		}
		fmt.Printf("Eval %s -> %d/%d passed (pass_rate=%.1f%%, W/tau=%.2f, W/A=%.2f, prefix_reuse=%.1f%%, ledger_p95=%d, report_max=%d, sec_bypass=%d, p95=%.1fms)\n  Report: %s\n",
			rep.SuiteID, rep.PassedTasks, rep.TotalTasks, rep.PassRate*100, rep.WTau, rep.WA, rep.PrefixReuseRate*100,
			rep.LedgerTokensP95, rep.ReportTokensMax, rep.SecurityBypass, rep.P95DispatchMS, *out)
		return nil

	case "compare":
		if len(args) < 3 {
			return fmt.Errorf("usage: alex eval compare <baseline.json> <candidate.json>")
		}
		base, err := loadReport(args[1])
		if err != nil {
			return err
		}
		cand, err := loadReport(args[2])
		if err != nil {
			return err
		}
		verdict := eval.Compare(base, cand)
		if cfg.JSONOut {
			printJSON(verdict)
		} else {
			fmt.Printf("Eval Compare: %s (pass_delta=%+.2f%%, W/tau_delta=%+.4f, W/A_delta=%+.4f, prefix_delta=%+.2f%%)\n",
				verdict.Verdict, verdict.PassRateDelta*100, verdict.WTauDelta, verdict.WADelta, verdict.PrefixRateDelta*100)
			if len(verdict.Reasons) > 0 {
				fmt.Printf("  Reasons: %s\n", strings.Join(verdict.Reasons, "; "))
			}
		}
		if verdict.Verdict != "PASS" {
			return fmt.Errorf("regression gate failed: %s", strings.Join(verdict.Reasons, "; "))
		}
		return nil

	default:
		return fmt.Errorf("unknown eval subcommand %q", args[0])
	}
}

func loadReport(path string) (eval.EvalReport, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return eval.EvalReport{}, err
	}
	var rep eval.EvalReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return eval.EvalReport{}, err
	}
	return rep, nil
}
