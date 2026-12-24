// Package cli is prawn's shared core: the flag data every command reads and
// the judge/apply/fetch plumbing the commands ride. The commands themselves
// live in the subpackages — cli/close (the checks) and cli/label — and
// main.go assembles the tree.
package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/katbyte/go-kt/clog"
	"github.com/katbyte/prawn/lib/ai"
	"github.com/katbyte/prawn/lib/db"
	"github.com/katbyte/prawn/lib/gh"
)

// viper keys shared between flag registration, env binding, and the
// ValidateParams PreRunE lists in all-cmds.go.
const (
	ParamTokenGH = "token-gh"
	ParamRepo    = "repo"
)

// ValidateParams returns a PreRunE ensuring the named viper keys are non-empty.
func ValidateParams(params []string) func(cmd *cobra.Command, args []string) error {
	return func(_ *cobra.Command, _ []string) error {
		for _, p := range params {
			if p == ParamRepo && strings.Contains(viper.GetString(p), ",") {
				return errors.New("GITHUB_REPOS names one repository for now: prawn does not do several yet")
			}
			if viper.GetString(p) != "" {
				continue
			}
			return errors.New(p + " parameter can't be empty")
		}
		return nil
	}
}

type FlagData struct {
	GH FlagsGitHub   `mapstructure:",squash"`
	TC FlagsTeamCity `mapstructure:",squash"`
	AI FlagsAI       `mapstructure:",squash"`

	Cmd   FlagsCommands   `mapstructure:",squash"`
	Modes FlagsApplyModes `mapstructure:",squash"`

	DBPath        string `mapstructure:"db"`
	KeepReactions int    `mapstructure:"keep-reactions"`
	As            string `mapstructure:"as"`
	DryRun        bool   `mapstructure:"dry-run"`
	Yes           bool   `mapstructure:"yes"`
	NoAutoFetch   bool   `mapstructure:"no-auto-fetch"`
}

type FlagsGitHub struct {
	Token string `mapstructure:"token-gh"`
	Repo  string `mapstructure:"repo"`
}

// FlagsTeamCity is where the acceptance tests run. All three set, fetch also
// collects each PR's test builds; any missing, prawn goes without them.
type FlagsTeamCity struct {
	Server  string `mapstructure:"tc-server"`  // host or url
	Token   string `mapstructure:"tc-token"`   // an access token that can view the project
	Project string `mapstructure:"tc-project"` // the project id the per-service builds live under
}

// Configured reports whether the TeamCity settings are all there.
func (t FlagsTeamCity) Configured() bool {
	return t.Server != "" && t.Token != "" && t.Project != ""
}

type FlagsAI struct {
	Enabled        bool   `mapstructure:"ai"`
	Cmd            string `mapstructure:"ai-cmd"`
	Model          string `mapstructure:"ai-model"`
	TimeoutMinutes int    `mapstructure:"ai-timeout"`
}

// FlagsCommands holds the flags that belong to a single command. They are
// registered on their command by the add*Flags helpers in all-cmds.go (scoped
// help), and BindCommandFlags merges the executing command's flags into viper
// at run time, so the values arrive here through GetFlags like every other
// flag. Only the running command's fields carry values; the rest stay zero
// and unread. Unlike the root flags none of these are bound to env vars.
type FlagsCommands struct {
	FetchFull     bool         `mapstructure:"full"`
	ReopenComment string       `mapstructure:"comment"`
	SrcDir        string       `mapstructure:"src-dir"`   // also PRAWN_SRC_DIR: a command flag with an env var, so reports stay one command
	Since         string       `mapstructure:"since"`     // also PRAWN_SINCE: the explore period's start, yyyy-mm-dd
	ViewFrom      string       `mapstructure:"view-from"` // also PRAWN_VIEW_FROM: the period the explore page opens on
	Report        FlagsReport  `mapstructure:",squash"`
	Explore       FlagsExplore `mapstructure:",squash"`
	MCP           FlagsMCP     `mapstructure:",squash"`
}

// FlagsMCP configures prawn mcp served over HTTP, where people sign in with GitHub. Each is also a PRAWN_MCP_ env var, the server's
// settings living with the rest of its env.
type FlagsMCP struct {
	Listen       string `mapstructure:"listen"`               // "" serves stdio; an address serves HTTP
	URL          string `mapstructure:"url"`                  // the address clients reach it at, https://prawn-mcp.example.com
	ClientID     string `mapstructure:"github-client-id"`     // the GitHub OAuth app people sign in through
	ClientSecret string `mapstructure:"github-client-secret"` // and its secret
	Secret       string `mapstructure:"secret"`               // what prawn signs its tokens with, so they outlive a restart

	// which tools a session gets: all of them unless told, the verdict tools only with EnableWrite, and with Ask each of those waits for a yes
	Toolsets    []string `mapstructure:"toolsets"`
	AllowTools  []string `mapstructure:"allow-tools"`
	DenyTools   []string `mapstructure:"deny-tools"`
	EnableWrite bool     `mapstructure:"enable-write"`
	Ask         bool     `mapstructure:"ask"`
}

// FlagsExplore configures prawn explore. WithAI and Limit are the report's
// flags of the same names, read from FlagsReport.
type FlagsExplore struct {
	Out    string `mapstructure:"explore-out"` // the html file to write
	Checks bool   `mapstructure:"checks"`      // run the close checks for the checks tab
	Serve  string `mapstructure:"serve"`       // "" writes and exits; a port or host:port serves the page until interrupted
	Admins string `mapstructure:"admins"`      // also PRAWN_ADMINS: the logins that may refresh and upload a database; "" is anyone
}

// FlagsReport configures prawn close report.
type FlagsReport struct {
	Out    string `mapstructure:"out"`     // directory to write the report files into
	WithAI bool   `mapstructure:"with-ai"` // AI-score every candidate and sort surest first
	Limit  int    `mapstructure:"limit"`   // cap candidates per check, for cheap test runs (0 = all)
}

// FlagsApplyModes is the tri-mode every check and labeller shares: act on the
// evidence alone, have the AI advise while a human confirms each one, or let
// the AI act unattended at or above a confidence. The flags are root
// persistent (registered in ConfigureFlags) since every check shares them;
// commands that mutate nothing simply never read them.
type FlagsApplyModes struct {
	Apply           bool    `mapstructure:"apply"`                    // act on the evidence, no AI
	ApplyWithAI     bool    `mapstructure:"apply-with-ai"`            // the AI scores, the human confirms each one
	ApplyWithAIAuto bool    `mapstructure:"apply-with-ai-auto-given"` // the AI scores, act at or above Threshold without asking
	Threshold       float64 `mapstructure:"apply-with-ai-auto"`       // auto-mode confidence floor
	Max             int     `mapstructure:"max"`                      // cap on mutations per run
}

func ConfigureFlags(root *cobra.Command) error {
	pflags := root.PersistentFlags()

	// GitHub Flags (FlagsGitHub)
	pflags.String(ParamTokenGH, "", "github token (consider exporting to GITHUB_TOKEN instead)")
	pflags.StringP(ParamRepo, "r", "hashicorp/terraform-provider-azurerm", "the owner/name of the repository to triage")

	// TeamCity Flags (FlagsTeamCity): optional, and only read
	pflags.String("tc-server", "", "teamcity host or url, for each PR's acceptance test results (or TC_SERVER)")
	pflags.String("tc-token", "", "teamcity access token (consider exporting to TC_TOKEN instead)")
	pflags.String("tc-project", "", "the teamcity project id the test builds live under (or TC_PROJECT)")

	// AI Flags (FlagsAI)
	pflags.Bool("ai", true, "use an AI CLI to judge the candidates each check finds")
	pflags.String("ai-cmd", "", "the AI CLI binary to invoke: claude, gemini, antigravity's agy, or IBM's bob (all run as <cmd> -p) — no default, set this or PRAWN_AI_CMD")
	pflags.String("ai-model", "", "the model to pass to the AI CLI via --model, e.g. fable, haiku, or a full model id — no default, set this or PRAWN_AI_MODEL")
	pflags.Int("ai-timeout", 10, "timeout, in minutes, for each AI CLI invocation")

	// General Flags (FlagData / Global)
	pflags.String("db", "prs.db", "path to the sqlite database")
	pflags.Int("keep-reactions", 10, "👍 count at or above which a PR is never auto-proposed for close")
	pflags.String("as", "", "who is making decisions (defaults to $USER); recorded on actions")
	pflags.Bool("dry-run", false, "show what would happen without changing anything on GitHub")
	pflags.BoolP("yes", "y", false, "skip confirmation prompts")
	pflags.Bool("no-auto-fetch", false, "never touch the network for freshness — run against the local db as-is")

	// Apply-mode Flags (FlagsApplyModes) — shared by the checks and labellers
	pflags.Bool("apply", false, "act on the evidence with no AI: checks close everything they list, labellers label everything")
	pflags.Bool("apply-with-ai", false, "the AI scores each candidate, you confirm each one interactively")
	pflags.Float64("apply-with-ai-auto", JudgeThreshold, fmt.Sprintf(
		"act on what the AI scores at or above this confidence (bare flag = %.2f, or --apply-with-ai-auto=0.85)", JudgeThreshold))
	pflags.Lookup("apply-with-ai-auto").NoOptDefVal = fmt.Sprintf("%g", JudgeThreshold)
	pflags.Int("max", 50, "maximum mutations (closes, labels) to apply this run")

	// Output Flags
	pflags.Bool("quiet", false, "minimal machine-readable output")
	pflags.Bool("silent", false, "suppress all output")
	pflags.BoolP("verbose", "v", false, "show extra detail (full bodies, comments, reasoning)")

	// binding map for viper/pflag -> env vars (first entry wins when multiple are set)
	m := map[string][]string{
		ParamTokenGH:         {"GITHUB_TOKEN"},
		ParamRepo:            {"GITHUB_REPOS"}, // plural for when there are several; one for now
		"tc-server":          {"TC_SERVER"},
		"tc-token":           {"TC_TOKEN"},
		"tc-project":         {"TC_PROJECT"},
		"ai":                 {"PRAWN_AI"},
		"ai-cmd":             {"PRAWN_AI_CMD"},
		"ai-model":           {"PRAWN_AI_MODEL"},
		"ai-timeout":         {"PRAWN_AI_TIMEOUT"},
		"db":                 {"PRAWN_DB"},
		"keep-reactions":     {"PRAWN_KEEP_REACTIONS"},
		"as":                 {"PRAWN_AS"},
		"dry-run":            {},
		"yes":                {},
		"apply":              {},
		"apply-with-ai":      {},
		"apply-with-ai-auto": {},
		"max":                {},
		"no-auto-fetch":      {"PRAWN_NO_AUTO_FETCH"},
		"quiet":              {"PRAWN_OUTPUT_QUIET"},
		"silent":             {"PRAWN_OUTPUT_SILENT"},
		"verbose":            {},
	}

	for name, envs := range m {
		if err := viper.BindPFlag(name, pflags.Lookup(name)); err != nil {
			return fmt.Errorf("error binding '%s' flag: %w", name, err)
		}

		if len(envs) > 0 {
			if err := viper.BindEnv(append([]string{name}, envs...)...); err != nil {
				return fmt.Errorf("error binding '%s' to env '%v' : %w", name, envs, err)
			}
		}
	}

	// --src-dir belongs to close deprecated and close report rather than the
	// root, but a provider checkout path is the kind of thing that lives in an
	// env var or .prawn once and never changes — so it alone gets an env binding
	if err := viper.BindEnv("src-dir", "PRAWN_SRC_DIR"); err != nil {
		return fmt.Errorf("error binding 'src-dir' to env: %w", err)
	}
	// --since likewise: the period a repo is explored over is a setting, not a
	// per-run choice, and fetch and explore must agree on it
	if err := viper.BindEnv("since", "PRAWN_SINCE"); err != nil {
		return fmt.Errorf("error binding 'since' to env: %w", err)
	}
	if err := viper.BindEnv("view-from", "PRAWN_VIEW_FROM"); err != nil {
		return fmt.Errorf("error binding 'view-from' to env: %w", err)
	}
	// who may refresh a served page is the server's setting, kept with the rest of its env
	if err := viper.BindEnv("admins", "PRAWN_ADMINS"); err != nil {
		return fmt.Errorf("error binding 'admins' to env: %w", err)
	}
	// prawn mcp's settings likewise, the secrets above all: they belong in the env, never on a command line
	for flag, env := range map[string]string{ //nolint:gosec // the names of env vars, not credentials
		"listen": "PRAWN_MCP_LISTEN", "url": "PRAWN_MCP_URL", "github-client-id": "PRAWN_MCP_GITHUB_CLIENT_ID", "github-client-secret": "PRAWN_MCP_GITHUB_CLIENT_SECRET", "secret": "PRAWN_MCP_SECRET",
		"toolsets": "PRAWN_MCP_TOOLSETS", "allow-tools": "PRAWN_MCP_ALLOW_TOOLS", "deny-tools": "PRAWN_MCP_DENY_TOOLS", "enable-write": "PRAWN_MCP_ENABLE_WRITE", "ask": "PRAWN_MCP_ASK",
	} {
		if err := viper.BindEnv(flag, env); err != nil {
			return fmt.Errorf("error binding '%s' to env: %w", flag, err)
		}
	}

	viper.SetConfigName(".prawn")
	viper.SetConfigType("env")
	if home, err := os.UserHomeDir(); err == nil {
		viper.AddConfigPath(home)
	}
	viper.AddConfigPath(".")

	if err := viper.ReadInConfig(); err != nil {
		if _, ok := errors.AsType[viper.ConfigFileNotFoundError](err); !ok {
			clog.Log.Errorf("Error reading config file: %v", err)
		}
	}
	// the file is env-format and its keys are env var names (GITHUB_REPOS=...),
	// but the flags above are bound to those names as ENV vars, not as config
	// keys — so export what the file holds, the real environment winning
	for _, k := range viper.AllKeys() {
		name := strings.ToUpper(k)
		if !strings.HasPrefix(name, "PRAWN_") && !strings.HasPrefix(name, "TC_") && name != "GITHUB_TOKEN" && name != "GITHUB_REPOS" {
			continue
		}
		if _, set := os.LookupEnv(name); !set {
			if err := os.Setenv(name, viper.GetString(k)); err != nil {
				return fmt.Errorf("exporting %s from the config file: %w", name, err)
			}
		}
	}

	return nil
}

// BindCommandFlags merges the executing command's flags into viper so
// GetFlags sees them alongside the root flags ConfigureFlags bound. Binding
// happens per run and only for the command actually executing, which is what
// lets same-named flags on different commands keep their own defaults.
func BindCommandFlags(cmd *cobra.Command) error {
	if err := viper.BindPFlags(cmd.Flags()); err != nil {
		return fmt.Errorf("binding %s flags: %w", cmd.Name(), err)
	}
	// --apply-with-ai-auto has NoOptDefVal: being given at all is the signal,
	// and viper only sees values — record presence under a synthetic key.
	if fl := cmd.Flags().Lookup("apply-with-ai-auto"); fl != nil {
		viper.Set("apply-with-ai-auto-given", fl.Changed)
	}
	return nil
}

// GetFlags returns the fully populated FlagData.
// We must unmarshal from Viper instead of using globally bound pflags variables
// because pflags only parses command-line arguments. Viper merges environment
// variables (and config files) on top of the CLI flags.
func GetFlags() *FlagData {
	var f FlagData
	if err := viper.Unmarshal(&f); err != nil {
		clog.Log.Fatalf("failed to unmarshal configuration: %v", err)
	}

	return &f
}

// RepoOwnerName splits the repo flag into owner and name.
func (f *FlagData) RepoOwnerName() (owner, name string, err error) {
	owner, name, ok := strings.Cut(f.GH.Repo, "/")
	if !ok || owner == "" || name == "" {
		return "", "", fmt.Errorf("repo %q is not in owner/name form", f.GH.Repo)
	}
	return owner, name, nil
}

// OpenDB opens the configured sqlite database.
func (f *FlagData) OpenDB() (*db.DB, error) {
	return db.Open(f.DBPath)
}

// NewGraphQL returns the GraphQL client for bulk reads.
func (f *FlagData) NewGraphQL() *gh.Client {
	return gh.NewClient(f.GH.Token)
}

// NewRepo returns the REST client for mutations.
func (f *FlagData) NewRepo() (gh.Repo, error) {
	owner, name, err := f.RepoOwnerName()
	if err != nil {
		return gh.Repo{}, err
	}
	return gh.NewRepo(owner, name, f.GH.Token), nil
}

// RequireAI errors unless both the AI CLI and model are configured. There are
// deliberately NO defaults for either: which CLI and which model judge is
// always an explicit choice — verdicts are cached per model, and a silently
// assumed model would decide real closes.
func (f *FlagData) RequireAI() error {
	if f.AI.Cmd == "" {
		return errors.New("no AI CLI configured — set --ai-cmd or PRAWN_AI_CMD (claude, gemini, agy, or bob)")
	}
	if f.AI.Model == "" {
		return errors.New("no AI model configured — set --ai-model or PRAWN_AI_MODEL (e.g. fable, haiku, or a full model id)")
	}
	return nil
}

// NewAI returns the configured AI CLI wrapper.
func (f *FlagData) NewAI() ai.AI {
	return ai.New(f.AI.Cmd, f.AI.Model, time.Duration(f.AI.TimeoutMinutes)*time.Minute)
}

// Decider returns who decisions are recorded as.
func (f *FlagData) Decider() string {
	if f.As != "" {
		return f.As
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "unknown"
}

// RepoTag is the wrangled repo coloured for display: white owner / cyan name.
func (f *FlagData) RepoTag() string {
	if owner, name, err := f.RepoOwnerName(); err == nil {
		return fmt.Sprintf("<white>%s</>/<cyan>%s</>", owner, name)
	}
	return f.GH.Repo
}

// PRURL builds the web url for a PR in the wrangled repo.
func (f *FlagData) PRURL(number int) string {
	return fmt.Sprintf("https://github.com/%s/pull/%d", f.GH.Repo, number)
}

// IssueURL builds the web url for an issue in the wrangled repo.
func (f *FlagData) IssueURL(number int) string {
	return fmt.Sprintf("https://github.com/%s/issues/%d", f.GH.Repo, number)
}

// SinceTime parses --since / PRAWN_SINCE (yyyy-mm-dd), zero when unset.
func (f *FlagData) SinceTime() (time.Time, error) {
	if f.Cmd.Since == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse("2006-01-02", f.Cmd.Since)
	if err != nil {
		return time.Time{}, fmt.Errorf("--since %q is not a yyyy-mm-dd date: %w", f.Cmd.Since, err)
	}
	return t.UTC(), nil
}
