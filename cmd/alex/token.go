package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func newTokenCmd(homeOverride *string) *cobra.Command {
	var hubID string
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Create, inspect, and revoke Hub access tokens and cached browser sessions",
	}
	cmd.PersistentFlags().StringVar(&hubID, "hub-id", fsroot.DefaultHubID, "Hub instance ID under $ALEX_HOME/hubs/<hub-id>")

	cmd.AddCommand(
		newTokenListCmd(homeOverride, &hubID),
		newTokenCreateCmd(homeOverride, &hubID),
		newTokenRevokeCmd(homeOverride, &hubID),
		newTokenSessionsCmd(homeOverride, &hubID),
		newTokenRevokeSessionCmd(homeOverride, &hubID),
		newTokenRevokeSessionsCmd(homeOverride, &hubID),
	)
	return cmd
}

func openLocalAuth(ctx context.Context, homeOverride, hubID string) (*vault.AuthService, func() error, error) {
	home, err := fsroot.ResolveHome(homeOverride)
	if err != nil {
		return nil, nil, err
	}
	hubRoot, err := home.OpenHub(hubID, false)
	if err != nil {
		return nil, nil, err
	}
	st, err := sqlite.Open(ctx, hubRoot.DBPath(), obs.NewMetrics())
	if err != nil {
		return nil, nil, errors.Join(err, hubRoot.Close())
	}
	cleanup := func() error {
		return errors.Join(st.Close(), hubRoot.Close())
	}
	return vault.NewAuthService(st.Auth()), cleanup, nil
}

func newTokenListCmd(homeOverride, hubID *string) *cobra.Command {
	var includeEphemeral, asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Hub access tokens (hashes are never printed)",
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			auth, cleanup, err := openLocalAuth(cmd.Context(), *homeOverride, *hubID)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, cleanup()) }()

			scope := domain.DefaultAuthScope()
			tokens, err := auth.ListAccessTokens(cmd.Context(), scope, includeEphemeral)
			if err != nil {
				return err
			}
			sessions, err := auth.ListSessions(cmd.Context(), scope, false)
			if err != nil {
				return err
			}
			counts := make(map[string]int, len(sessions))
			for _, s := range sessions {
				if s.AccessTokenID != "" {
					counts[s.AccessTokenID]++
				}
			}
			if asJSON {
				type row struct {
					ID             string     `json:"id"`
					Name           string     `json:"name"`
					Scopes         []string   `json:"scopes"`
					ActiveSessions int        `json:"active_sessions"`
					Ephemeral      bool       `json:"ephemeral"`
					ExpiresAt      *time.Time `json:"expires_at"`
					RevokedAt      *time.Time `json:"revoked_at"`
					CreatedAt      time.Time  `json:"created_at"`
				}
				rows := make([]row, 0, len(tokens))
				for _, t := range tokens {
					rows = append(rows, row{
						ID:             t.ID,
						Name:           t.Name,
						Scopes:         t.Scopes,
						ActiveSessions: counts[t.ID],
						Ephemeral:      vault.IsEphemeralRunToken(t.Name),
						ExpiresAt:      t.ExpiresAt,
						RevokedAt:      t.RevokedAt,
						CreatedAt:      t.CreatedAt,
					})
				}
				raw, err := json.Marshal(rows)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", raw)
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			if _, err := fmt.Fprintln(tw, "ID\tNAME\tSCOPES\tSESSIONS\tSTATUS\tCREATED"); err != nil {
				return err
			}
			now := time.Now().UTC()
			for _, t := range tokens {
				status := "active"
				switch {
				case t.RevokedAt != nil:
					status = "revoked"
				case t.ExpiresAt != nil && now.After(*t.ExpiresAt):
					status = "expired"
				case t.ExpiresAt != nil:
					status = "expires " + t.ExpiresAt.Format(time.RFC3339)
				}
				if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n",
					t.ID, t.Name, strings.Join(t.Scopes, ","), counts[t.ID], status, t.CreatedAt.Format(time.RFC3339)); err != nil {
					return err
				}
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&includeEphemeral, "include-ephemeral", false, "Include auto-minted per-run MCP tokens")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newTokenCreateCmd(homeOverride, hubID *string) *cobra.Command {
	var (
		name   string
		scopes []string
		ttl    time.Duration
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a new revocable access token (plaintext shown once)",
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("--name is required")
			}
			auth, cleanup, err := openLocalAuth(cmd.Context(), *homeOverride, *hubID)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, cleanup()) }()

			issued, err := auth.CreateAccessToken(cmd.Context(), domain.DefaultAuthScope(), name, scopes, ttl)
			if err != nil {
				return err
			}
			if asJSON {
				raw, err := json.Marshal(map[string]any{
					"id":         issued.Record.ID,
					"name":       issued.Record.Name,
					"scopes":     issued.Record.Scopes,
					"expires_at": issued.Record.ExpiresAt,
					"created_at": issued.Record.CreatedAt,
					"token":      issued.Token,
				})
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", raw)
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "id: %s\nname: %s\nscopes: %s\ntoken: %s\n",
				issued.Record.ID, issued.Record.Name, strings.Join(issued.Record.Scopes, ","), issued.Token)
			return err
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Human-readable token label (e.g. web-work-browser)")
	cmd.Flags().StringSliceVar(&scopes, "scope", []string{vault.ScopeAPIFull}, "Granted scopes (api:full, *, events:ingest, mcp:private, mcp:space, mcp:external_safe)")
	cmd.Flags().DurationVar(&ttl, "ttl", 0, "Optional expiry duration (0 = never expires until revoked)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newTokenRevokeCmd(homeOverride, hubID *string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "revoke <token-id>",
		Short: "Revoke an access token and atomically revoke all cached browser sessions issued from it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (retErr error) {
			auth, cleanup, err := openLocalAuth(cmd.Context(), *homeOverride, *hubID)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, cleanup()) }()

			cascaded, err := auth.RevokeAccessToken(cmd.Context(), domain.DefaultAuthScope(), args[0])
			if err != nil {
				return err
			}
			if asJSON {
				raw, err := json.Marshal(map[string]any{
					"status":           "revoked",
					"token_id":         args[0],
					"revoked_sessions": cascaded,
				})
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", raw)
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "revoked token %s (cascaded %d active browser session(s))\n", args[0], cascaded)
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newTokenSessionsCmd(homeOverride, hubID *string) *cobra.Command {
	var includeInactive, asJSON bool
	cmd := &cobra.Command{
		Use:   "sessions",
		Short: "List cached browser sessions",
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			auth, cleanup, err := openLocalAuth(cmd.Context(), *homeOverride, *hubID)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, cleanup()) }()

			scope := domain.DefaultAuthScope()
			sessions, err := auth.ListSessions(cmd.Context(), scope, includeInactive)
			if err != nil {
				return err
			}
			if asJSON {
				type row struct {
					ID            string     `json:"id"`
					AccessTokenID string     `json:"access_token_id,omitempty"`
					ClientIP      string     `json:"client_ip,omitempty"`
					UserAgent     string     `json:"user_agent,omitempty"`
					CreatedAt     time.Time  `json:"created_at"`
					ExpiresAt     time.Time  `json:"expires_at"`
					RevokedAt     *time.Time `json:"revoked_at"`
				}
				rows := make([]row, 0, len(sessions))
				for _, s := range sessions {
					rows = append(rows, row{
						ID:            s.ID,
						AccessTokenID: s.AccessTokenID,
						ClientIP:      s.ClientIP,
						UserAgent:     s.UserAgent,
						CreatedAt:     s.CreatedAt,
						ExpiresAt:     s.ExpiresAt,
						RevokedAt:     s.RevokedAt,
					})
				}
				raw, err := json.Marshal(rows)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", raw)
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			if _, err := fmt.Fprintln(tw, "SESSION_ID\tTOKEN_ID\tCLIENT_IP\tEXPIRES\tSTATUS"); err != nil {
				return err
			}
			now := time.Now().UTC()
			for _, s := range sessions {
				status := "active"
				if s.RevokedAt != nil {
					status = "revoked"
				} else if now.After(s.ExpiresAt) {
					status = "expired"
				}
				tokID := s.AccessTokenID
				if tokID == "" {
					tokID = "(legacy)"
				}
				ip := s.ClientIP
				if ip == "" {
					ip = "-"
				}
				if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
					s.ID, tokID, ip, s.ExpiresAt.Format(time.RFC3339), status); err != nil {
					return err
				}
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&includeInactive, "include-inactive", false, "Include revoked and expired sessions")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newTokenRevokeSessionCmd(homeOverride, hubID *string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "revoke-session <session-id>",
		Short: "Revoke one cached browser session by ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (retErr error) {
			auth, cleanup, err := openLocalAuth(cmd.Context(), *homeOverride, *hubID)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, cleanup()) }()
			if err := auth.RevokeSessionByID(cmd.Context(), domain.DefaultAuthScope(), args[0]); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "revoked session %s\n", args[0])
			return err
		},
	}
	return cmd
}

func newTokenRevokeSessionsCmd(homeOverride, hubID *string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "revoke-sessions",
		Short: "Revoke all active cached browser sessions",
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			auth, cleanup, err := openLocalAuth(cmd.Context(), *homeOverride, *hubID)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, cleanup()) }()
			n, err := auth.RevokeAllSessions(cmd.Context(), domain.DefaultAuthScope(), "")
			if err != nil {
				return err
			}
			if asJSON {
				raw, err := json.Marshal(map[string]any{
					"status":           "revoked",
					"revoked_sessions": n,
				})
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", raw)
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "revoked %d active browser session(s)\n", n)
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}
