// Package mcp is prawn mcp: the explore page's PRs, the close checks, audits of the queue and the steps for acting on a PR, served to an AI over the
// Model Context Protocol. Prawn only reads GitHub here; an action the steps describe is done by the AI with the person's own GitHub access.
package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/gookit/color"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/katbyte/go-kt/clog"
	"github.com/katbyte/go-kt/cout"
	"github.com/katbyte/go-kt/text"
	"github.com/katbyte/go-kt/version"
	"github.com/katbyte/prawn/cli"
)

// Command returns prawn mcp, which serves, and its commands to check what it would serve.
func Command() *cobra.Command {
	c := &cobra.Command{
		Use:   "mcp",
		Short: "serves the PRs, the close checks, audits and the steps for acting on a PR to an AI, over MCP",
		Long: `Serves what the explore page shows to an AI client over the Model Context Protocol, on stdio for a client that starts it: list
the PRs and read one in full, count them over a period, audit the queue for what needs doing (the close checks' candidates among it),
and get the steps to review, merge, close, label or nudge one PR with the person's own GitHub access. prawn itself changes nothing on
GitHub. With --enable-write it also loads the verdict tools, which write an AI's judgement of a close candidate to prawn's own database;
--ask has each of those wait for the person's yes.

It answers from the database as it is (--db or PRAWN_DB) over the period since --since (or PRAWN_SINCE), and reads it again when it
changes. A provider checkout (--src-dir or PRAWN_SRC_DIR) lets every close check run.

  claude mcp add prawn -- prawn mcp --db /path/to/prs.db

With --listen it serves over HTTP at <PRAWN_MCP_URL>/mcp instead, for everyone in the maintainers group: a client signs them in
with GitHub, through a GitHub OAuth app whose callback is <PRAWN_MCP_URL>/oauth/callback. It needs PRAWN_MCP_URL,
PRAWN_MCP_GITHUB_CLIENT_ID, PRAWN_MCP_GITHUB_CLIENT_SECRET and PRAWN_MCP_SECRET (openssl rand -hex 32; changing it signs everyone out).

  claude mcp add --transport http prawn https://prawn-mcp.example.com/mcp

prawn mcp info checks the settings and prints what it would serve, prawn mcp tools lists the tools, and prawn mcp call runs one.`,
		Args:          cobra.NoArgs,
		PreRunE:       cli.ValidateParams([]string{cli.ParamRepo, "db"}),
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			return serve(cmd.Context(), cli.GetFlags())
		},
	}

	pf := c.PersistentFlags()
	pf.String("since", "", "the period's start (yyyy-mm-dd): every PR open at any point since — or set PRAWN_SINCE")
	pf.String("src-dir", "", "a local checkout of the provider, so every close check runs (or PRAWN_SRC_DIR)")
	pf.StringSlice("toolsets", nil, "the groups of tools to load: all (the default), core, prs, audits, verdicts, or a family like audit; core always comes (or PRAWN_MCP_TOOLSETS)")
	pf.StringSlice("allow-tools", nil, "load these tools by name: names, globs like audit_*, or essential. On its own, only these; beside --toolsets, these as well (or PRAWN_MCP_ALLOW_TOOLS)")
	pf.StringSlice("deny-tools", nil, "never load these tools, whatever asked for them: names or globs (or PRAWN_MCP_DENY_TOOLS)")
	pf.Bool("enable-write", false, "load the verdict tools, which write to prawn's own database, never to GitHub (or PRAWN_MCP_ENABLE_WRITE)")
	pf.Bool("ask", false, "with --enable-write: each call of a verdict tool waits for the person at the client to say yes (or PRAWN_MCP_ASK)")
	pf.String("listen", "", "serve over HTTP on this address (a port like 8766, or host:port) to people who sign in with GitHub, instead of stdio (or PRAWN_MCP_LISTEN)")
	pf.String("url", "", "with --listen: the https address clients reach it at, which GitHub sends people back to (or PRAWN_MCP_URL)")
	pf.String("github-client-id", "", "with --listen: the GitHub OAuth app people sign in through — set PRAWN_MCP_GITHUB_CLIENT_ID instead")
	pf.String("github-client-secret", "", "with --listen: the OAuth app's secret — set PRAWN_MCP_GITHUB_CLIENT_SECRET instead")
	pf.String("secret", "", "with --listen: what prawn signs its tokens with, at least 32 characters (openssl rand -hex 32) — set PRAWN_MCP_SECRET instead")

	c.AddCommand(infoCmd(), toolsCmd(), callCmd())

	return c
}

// options is the tool selection the settings ask for.
func options(f *cli.FlagData) Options {
	m := f.Cmd.MCP

	return Options{Toolsets: m.Toolsets, Allow: m.AllowTools, Deny: m.DenyTools, EnableWrite: m.EnableWrite, Ask: m.Ask, As: cmp.Or(f.As, os.Getenv("USER"), "local")}
}

// quiet sends what prawn has to say to stderr without colours: on stdio the client reads stdout as the protocol and shows stderr as the server's
// log, and over HTTP it is a container's log.
func quiet() {
	cout.Out = os.Stderr
	color.Disable()
}

// opened is the store over the database the settings name, checked first: the period's start set, the database there.
func opened(f *cli.FlagData) (*store, error) {
	since, err := f.SinceTime()
	if err != nil {
		return nil, err
	}
	if since.IsZero() {
		return nil, errors.New("prawn mcp needs the period's start: set --since or PRAWN_SINCE (yyyy-mm-dd)")
	}
	if _, err := os.Stat(f.DBPath); err != nil {
		return nil, fmt.Errorf("no database at %s: run prawn fetch first, or point --db or PRAWN_DB at one", f.DBPath)
	}

	return newStore(f, since), nil
}

func serve(ctx context.Context, f *cli.FlagData) error {
	quiet()

	st, err := opened(f)
	if err != nil {
		return err
	}

	// over HTTP everything it needs is checked before the database is read: a missing secret should say so at once
	var base *url.URL
	var maintainers []string
	if f.Cmd.MCP.Listen != "" {
		if base, maintainers, err = httpSettings(f); err != nil {
			return err
		}
	}

	srv, names, err := newServer(st, f.GH.Repo, options(f))
	if err != nil {
		return err
	}
	clog.Log.Infof("loaded %d tools", len(names))

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go st.run(ctx)

	if base != nil {
		return serveHTTP(ctx, srv, f, base, maintainers)
	}

	return srv.Run(ctx, &sdk.StdioTransport{})
}

// connected is a client session to a server in this process, so what a command prints is what a client would be sent.
func connected(ctx context.Context, srv *sdk.Server) (*sdk.ClientSession, error) {
	serverSide, clientSide := sdk.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, serverSide, nil); err != nil {
		return nil, err
	}

	return sdk.NewClient(&sdk.Implementation{Name: "prawn", Version: version.Version}, nil).Connect(ctx, clientSide, nil)
}

// called is one tool's answer through a client session, or what it said was wrong.
func called(ctx context.Context, session *sdk.ClientSession, name string, arguments map[string]any) (any, error) {
	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		return nil, err
	}
	if res.IsError {
		var said []string
		for _, c := range res.Content {
			if tc, ok := c.(*sdk.TextContent); ok {
				said = append(said, tc.Text)
			}
		}

		return nil, errors.New(strings.Join(said, "; "))
	}

	return res.StructuredContent, nil
}

func infoCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "info",
		Short:         "check the settings and print what prawn mcp would serve",
		Long:          `Reads the database and prints what server_info would say: the repository and period, the last sync, the PRs by state, the tools that would load, and, with --listen, whether serving over HTTP has everything it needs. It starts no server and prints no secret.`,
		Args:          cobra.NoArgs,
		PreRunE:       cli.ValidateParams([]string{cli.ParamRepo, "db"}),
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			return info(cmd.Context(), cli.GetFlags(), cmd.OutOrStdout())
		},
	}
}

func info(ctx context.Context, f *cli.FlagData, out interface{ Write([]byte) (int, error) }) error {
	quiet()
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }

	st, err := opened(f)
	if err != nil {
		return err
	}
	srv, names, err := newServer(st, f.GH.Repo, options(f))
	if err != nil {
		return err
	}
	// the PRs alone: the checks take minutes, and say nothing about whether the settings are right
	st.build(false)

	session, err := connected(ctx, srv)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()

	answer, err := called(ctx, session, "server_info", nil)
	if err != nil {
		return err
	}
	var si serverInfoOut
	if raw, err := json.Marshal(answer); err != nil || json.Unmarshal(raw, &si) != nil {
		return fmt.Errorf("server_info answered what prawn cannot read: %v", answer)
	}

	say("prawn %s, serving %s from %s", si.Version, si.Repo, f.DBPath)
	say("  every PR open since %s: %d open, %d merged, %d closed", si.Since, si.PRs.Open, si.PRs.Merged, si.PRs.Closed)
	if si.Synced != "" {
		say("  last synced with github %s UTC, %.1f hours ago", si.Synced, *si.SyncedHours)
	}
	if si.Note != "" {
		say("  %s", si.Note)
	}
	if st.srcDir != "" {
		say("  the close checks run on the checkout at %s", st.srcDir)
	} else {
		say("  no provider checkout: the deprecated check and resolved's landed class are left out (--src-dir or PRAWN_SRC_DIR)")
	}
	writes := "read only: --enable-write loads the verdict tools"
	if si.Writes {
		writes = "the verdict tools write to prawn's database"
		if si.Asks {
			writes += ", each asking first"
		}
	}
	say("  %d tools load (%s): prawn mcp tools lists them", len(names), writes)

	if f.Cmd.MCP.Listen == "" {
		say("  serves over stdio; --listen serves over HTTP")

		return nil
	}
	base, maintainers, err := httpSettings(f)
	if err != nil {
		return err
	}
	say("  serves over HTTP at %s/mcp, listening on %s, to the %d logins of the %s group, who sign in with github", base, listenAddr(f.Cmd.MCP.Listen), len(maintainers), cli.MaintainersGroup())

	return nil
}

func toolsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tools",
		Short: "list the tools, by toolset, that the settings would load",
		Long: `Lists every tool prawn mcp would load with the settings given, by toolset, with what each does. It needs no database.

  prawn mcp tools                         # every read tool
  prawn mcp tools --enable-write          # and the verdict tools
  prawn mcp tools --toolsets audits       # the audits, and core
  prawn mcp tools -q                      # names only`,
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			names, _ := cmd.Flags().GetBool("quiet-names")
			return listTools(cmd.OutOrStdout(), options(cli.GetFlags()), names)
		},
	}
	cmd.Flags().BoolP("quiet-names", "q", false, "print the tool names only")

	return cmd
}

func listTools(out interface{ Write([]byte) (int, error) }, opts Options, namesOnly bool) error {
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }

	list, err := Describe(opts)
	if err != nil {
		return err
	}
	if namesOnly {
		for _, t := range list {
			say("%s", t.Name)
		}

		return nil
	}

	byset := map[string][]ToolInfo{}
	kinds := map[string]int{}
	for _, t := range list {
		byset[t.Toolset] = append(byset[t.Toolset], t)
		kinds[t.Kind]++
	}
	for _, set := range ToolsetOrder {
		if len(byset[set]) == 0 {
			continue
		}
		say("\n%s (%d)", set, len(byset[set]))
		for _, t := range byset[set] {
			mark := ""
			if t.Kind != "read" {
				mark = " [" + t.Kind
				if t.Asks {
					mark += ", asks"
				}
				mark += "]"
			}
			say("  %-24s %s%s", t.Name, text.FirstSentence(t.Description), mark)
		}
	}
	say("\n%d tools: %d read, %d write", len(list), kinds["read"], kinds["write"])
	say("toolsets: all, %s; families: %s", strings.Join(ToolsetNames(), ", "), strings.Join(FamilyNames(), ", "))
	say("pick with --toolsets (PRAWN_MCP_TOOLSETS), core always comes; --allow-tools and --deny-tools add and take away by name; --enable-write loads the verdict tools")

	return nil
}

func callCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "call <tool> [argument=value ...]",
		Short: "call one tool and print its answer as JSON",
		Long: `Calls a tool as an MCP client would and prints its answer as JSON, so a lookup or an audit can be run from a shell or a script. It
waits for the close checks to run first, as a server would have them.

  prawn mcp call server_info
  prawn mcp call pr_get number=12345
  prawn mcp call audit_unanswered service=network limit=5

A value that reads as JSON is sent as it reads (a number, true, a list) and anything else as text.`,
		Args:          cobra.MinimumNArgs(1),
		PreRunE:       cli.ValidateParams([]string{cli.ParamRepo, "db"}),
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			return call(cmd.Context(), cli.GetFlags(), cmd.OutOrStdout(), args[0], args[1:])
		},
	}
}

func call(ctx context.Context, f *cli.FlagData, out interface{ Write([]byte) (int, error) }, tool string, args []string) error {
	quiet()

	arguments := map[string]any{}
	for _, arg := range args {
		name, value, ok := strings.Cut(arg, "=")
		if !ok || name == "" {
			return fmt.Errorf("%q is not an argument=value", arg)
		}

		var parsed any
		if err := json.Unmarshal([]byte(value), &parsed); err != nil {
			parsed = value
		}
		arguments[name] = parsed
	}

	st, err := opened(f)
	if err != nil {
		return err
	}
	srv, _, err := newServer(st, f.GH.Repo, options(f))
	if err != nil {
		return err
	}
	st.build(false)
	st.build(true)

	session, err := connected(ctx, srv)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()

	answer, err := called(ctx, session, tool, arguments)
	if err != nil {
		return err
	}

	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)

	return enc.Encode(answer)
}
