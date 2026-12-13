package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/spf13/cobra"
)

func newProfileRepairCmd(homeOverride *string) *cobra.Command {
	var hubID string
	var apply bool
	var expected int
	c := &cobra.Command{Use: "repair-profiles", Short: "Preview stale unversioned repository drafts and queue an index-only rebuild", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
		if os.Getenv("ALEX_MANAGED_RUN") != "" {
			return domain.ErrForbidden
		}
		home, err := fsroot.ResolveHome(*homeOverride)
		if err != nil {
			return err
		}
		root, err := home.OpenHub(hubID, false)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, root.Close()) }()
		ctx := cmd.Context()
		st, err := sqlite.Open(ctx, root.DBPath(), obs.NewMetrics())
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, st.Close()) }()
		svc := engine.NewService(st, obs.NewMetrics())
		defer svc.Close()
		result, err := svc.RepairInterruptedProfiles(ctx, domain.DefaultAuthScope(), apply, expected)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "eligible=%d obsolete_gates=%d queued=%d model_calls=0\n", result.Jobs, result.Gates, result.Applied)
		return err
	}}
	c.Flags().StringVar(&hubID, "hub-id", fsroot.DefaultHubID, "Hub instance")
	c.Flags().BoolVar(&apply, "apply", false, "Retire matched tasks and enqueue deterministic rebuilds")
	c.Flags().IntVar(&expected, "expect", 0, "Required number of matching jobs when applying")
	return c
}
