package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

type deskRow struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Detail    string `json:"detail,omitempty"`
	Remainder string `json:"remainder,omitempty"`
	Version   string `json:"version,omitempty"`
	Revision  int    `json:"revision,omitempty"`
	Input     string `json:"input,omitempty"`
	Thread    string `json:"thread_id,omitempty"`
	Mission   string `json:"mission_id,omitempty"`
	Result    string `json:"result_id,omitempty"`
	Since     string `json:"since"`
}

// runDeskCmd lists what is still open on the owner's page and closes what he
// names, as its buttons do. There is no way to close everything at once: each
// matter is named, and one that moved on meanwhile is refused by the Hub.
func runDeskCmd(ctx context.Context, cfg appConfig, args []string) error {
	usage := errors.New("usage: alex desk ls | alex desk complete|shelve <id> [<id>]")
	if len(args) == 0 || args[0] != "ls" && (len(args) < 2 || args[0] != "complete" && args[0] != "shelve") {
		return usage
	}
	var open struct {
		Desk []deskRow `json:"desk"`
	}
	if err := requestJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/progress", nil, &open, true); err != nil {
		return err
	}
	if args[0] == "ls" {
		if cfg.JSONOut {
			printJSON(open.Desk)
			return nil
		}
		for _, row := range open.Desk {
			fmt.Printf("%s  %-11s %s\n", row.ID, row.State, row.Title)
		}
		return nil
	}
	rows := make(map[string]deskRow, len(open.Desk))
	for _, row := range open.Desk {
		rows[row.ID] = row
	}
	var failed error
	for _, id := range args[1:] {
		row, ok := rows[id]
		err := errors.New("not open")
		if ok {
			err = closeDeskRow(ctx, cfg, row, args[0])
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s %s: %w", id, row.Title, err))
			continue
		}
		fmt.Printf("%s  %s  %s\n", args[0], id, row.Title)
	}
	return failed
}

func closeDeskRow(ctx context.Context, cfg appConfig, row deskRow, action string) error {
	thread := cfg.HubURL + "/api/v1/threads/" + url.PathEscape(row.Thread)
	switch {
	case row.State == "owner" && row.Remainder == "" || row.State == "doing":
		return errors.New("still being worked on or waiting for an answer")
	case row.Remainder != "":
		return requestJSON(ctx, http.MethodPatch, thread, map[string]any{"settle": action, "remainder_id": row.ID, "remainder_version": row.Version}, nil, true)
	case row.Mission != "" && row.Revision > 0:
		change := map[string]any{"revision": row.Revision, "action": action, "expected_input": row.Input}
		if action == "complete" {
			change["checked"] = []int{} // criteria are confirmed on the page alone
		}
		return requestJSON(ctx, http.MethodPost, cfg.HubURL+"/api/v1/missions/"+url.PathEscape(row.Mission)+"/workspace", change, nil, true)
	case row.Result != "":
		closed := map[string]string{"complete": "done", "shelve": "dropped"}[action]
		return requestJSON(ctx, http.MethodPost, cfg.HubURL+"/api/v1/results/"+url.PathEscape(row.Result), map[string]string{"closed": closed}, nil, true)
	case row.Thread != "" && row.Input != "":
		return requestJSON(ctx, http.MethodPatch, thread, map[string]string{"settle": action, "input": row.Input}, nil, true)
	}
	return errors.New("nothing to close it by")
}
