package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strings"

	"famo/internal/tasks"
)

const tokenUsage = `usage:
  famo token create -db PATH --name NAME [--scopes read,write,complete]
  famo token list -db PATH
  famo token revoke -db PATH ID`

// runToken manages local API access tokens without the desktop app, for the
// command-line server and headless setups.
func runToken(ctx context.Context, args []string, defaultDB string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(tokenUsage)
	}
	command, args := args[0], args[1:]
	flags := flag.NewFlagSet("famo token "+command, flag.ContinueOnError)
	db := flags.String("db", defaultDB, "SQLite database path")
	name := flags.String("name", "", "connection name shown in Settings → Agents")
	scopes := flags.String("scopes", strings.Join(tasks.DefaultAgentScopes, ","), "comma-separated scopes: read, write, complete, workspace")
	if err := flags.Parse(args); err != nil {
		return err
	}
	store, err := tasks.Open(*db)
	if err != nil {
		return err
	}
	defer store.Close()
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	switch command {
	case "create":
		if flags.NArg() != 0 {
			return errors.New(tokenUsage)
		}
		parsed, err := tasks.ParseScopes(*scopes)
		if err != nil {
			return err
		}
		token, secret, err := store.CreateAPIToken(ctx, tasks.TokenKindAgent, *name, parsed)
		if err != nil {
			return err
		}
		return encoder.Encode(struct {
			tasks.APIToken
			Token string `json:"token"`
		}{token, secret})
	case "list":
		if flags.NArg() != 0 {
			return errors.New(tokenUsage)
		}
		list, err := store.ListAPITokens(ctx, "")
		if err != nil {
			return err
		}
		return encoder.Encode(list)
	case "revoke":
		if flags.NArg() != 1 {
			return errors.New(tokenUsage)
		}
		if err := store.RevokeAPIToken(ctx, flags.Arg(0)); err != nil {
			return err
		}
		return encoder.Encode(map[string]any{"id": flags.Arg(0), "revoked": true})
	default:
		return errors.New(tokenUsage)
	}
}
