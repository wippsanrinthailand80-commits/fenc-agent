package main

// Interactive FenC shell. Design direction: Dark Technical / High-Density Tool.
// Primary focus = the prompt and streamed agent output; structure via thin
// rules and indentation, not cards. Fixed token set (no per-section drift).
//
// Tokens: default terminal bg · amber prompt · bold fenc · cyan tools ·
// dim rules/metadata · red error · green success · 2-space indent · 1 blank line gap.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"fencagent/host-go/bridge"
)

const (
	reset = "\x1b[0m"
	dim   = "\x1b[2m"
	bold  = "\x1b[1m"
	amber = "\x1b[38;5;214m"
	cyan  = "\x1b[38;5;80m"
	red   = "\x1b[31m"
	green = "\x1b[32m"
)

var (
	errInterrupt = errors.New("interrupt")
	replExit     = -1
)

// lineSource is injectable so the REPL is testable without a TTY.
type lineSource interface {
	ReadLine(prompt string) (string, error)
}

type bufioLines struct {
	r   *bufio.Reader
	out io.Writer
}

func (b *bufioLines) ReadLine(prompt string) (string, error) {
	fmt.Fprint(b.out, prompt)
	s, err := b.r.ReadString('\n')
	if err != nil && (err != io.EOF || s == "") {
		return "", err
	}
	fmt.Fprintln(b.out)
	return strings.TrimRight(s, "\r\n"), err
}

type ttyLines struct {
	out     io.Writer
	fd      int
	history *[]string
}

// ReadLine is a small raw-mode line editor: ↑/↓ history, ←/→ cursor,
// Home/End, Backspace, Ctrl+C interrupt, Ctrl+D EOF. Enter submits;
// Ctrl+J, Shift+Enter, or Alt+Enter insert a newline (multi-line prompts).
// Terminal is restored before returning so confirmations and subprocesses
// behave normally.
func (t *ttyLines) ReadLine(prompt string) (string, error) {
	if !term.IsTerminal(t.fd) {
		return (&bufioLines{r: bufio.NewReader(os.Stdin), out: t.out}).ReadLine(prompt)
	}
	old, err := term.MakeRaw(t.fd)
	if err != nil {
		return (&bufioLines{r: bufio.NewReader(os.Stdin), out: t.out}).ReadLine(prompt)
	}
	defer term.Restore(t.fd, old)

	line := []rune{}
	pos := 0
	histIdx := len(*t.history) // one past last
	saved := ""

	drawn := 1
	redraw := func() {
		text := prompt + string(line)
		if drawn > 1 {
			fmt.Fprintf(t.out, "\x1b[%dA", drawn-1)
		}
		fmt.Fprint(t.out, "\r\x1b[J"+text+reset)
		drawn = strings.Count(text, "\n") + 1
		if back := len(line) - pos; back > 0 {
			fmt.Fprintf(t.out, "\x1b[%dD", back)
		}
	}
	fmt.Fprint(t.out, prompt)

	buf := make([]byte, 1)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil || n == 0 {
			fmt.Fprintln(t.out)
			return "", io.EOF
		}
		switch b := buf[0]; {
		case b == '\n': // Ctrl+J inserts a newline
			line = append(line, 0)
			copy(line[pos+1:], line[pos:])
			line[pos] = '\n'
			pos++
			redraw()

		case b == '\r': // Enter submits
			fmt.Fprintln(t.out)
			val := strings.TrimSpace(string(line))
			if val != "" {
				*t.history = append(*t.history, val)
			}
			return string(line), nil

		case b == 0x7f || b == 0x08: // Backspace
			if pos > 0 {
				copy(line[pos-1:], line[pos:])
				line = line[:len(line)-1]
				pos--
				redraw()
			}

		case b == 0x03: // Ctrl+C
			fmt.Fprintln(t.out, "^C")
			return "", errInterrupt

		case b == 0x04: // Ctrl+D
			if len(line) == 0 {
				fmt.Fprintln(t.out)
				return "", io.EOF
			}

		case b == 0x1b: // escape sequence
			seq := make([]byte, 2)
			if _, err := io.ReadFull(os.Stdin, seq); err != nil {
				continue
			}
			if seq[0] == '\r' || seq[0] == '\n' { // Shift/Alt+Enter -> newline
				line = append(line, 0)
				copy(line[pos+1:], line[pos:])
				line[pos] = '\n'
				pos++
				redraw()
				continue
			}
			if seq[0] != '[' {
				continue
			}
			h := *t.history
			switch seq[1] {
			case 'A': // up
				if len(h) > 0 {
					if histIdx == len(h) {
						saved = string(line)
					}
					if histIdx > 0 {
						histIdx--
						line = []rune(h[histIdx])
						pos = len(line)
						redraw()
					}
				}
			case 'B': // down
				if histIdx < len(h) {
					histIdx++
					if histIdx == len(h) {
						line = []rune(saved)
					} else {
						line = []rune(h[histIdx])
					}
					pos = len(line)
					redraw()
				}
			case 'C': // right
				if pos < len(line) {
					pos++
					fmt.Fprint(t.out, "\x1b[C")
				}
			case 'D': // left
				if pos > 0 {
					pos--
					fmt.Fprint(t.out, "\x1b[D")
				}
			case 'H': // Home
				pos = 0
				redraw()
			case 'F': // End
				pos = len(line)
				redraw()
			}

		case b >= 0x20 && b < 0x7f: // printable ASCII
			line = append(line, 0)
			copy(line[pos+1:], line[pos:])
			line[pos] = rune(b)
			pos++
			redraw()
		}
	}
}

type turnState struct {
	messages []Message
	before   *WorkState
	after    *WorkState
}

type repl struct {
	out, errOut  io.Writer
	lines        lineSource
	root         string
	model        string
	provider     string
	yes          bool
	history      []string
	llm          *LLMClient
	todos        *TodoStore
	sessions     *SessionStore
	session      *Session
	agentRole    string
	system       string
	undoStack    []turnState
	redoStack    []turnState
	skills       []Skill
	activeSkills []string
}

func newREPL(out, errOut io.Writer, in *os.File) *repl {
	r := &repl{out: out, errOut: errOut, root: envOr("FENC_ROOT", "."), model: envOr("FENC_MODEL", "gpt-4o-mini")}
	r.todos = NewTodoStore(r.root)
	r.sessions = NewSessionStore(r.root)
	r.session = r.sessions.Create(r.root)
	r.agentRole = "build"
	r.provider = detectProvider().Name
	r.skills = loadSkills(r.root)
	fd := int(in.Fd())
	if term.IsTerminal(fd) {
		r.lines = &ttyLines{out: out, fd: fd, history: &r.history}
	} else {
		r.lines = &bufioLines{r: bufio.NewReader(in), out: out}
	}
	return r
}

func replMain() int {
	r := newREPL(os.Stdout, os.Stderr, os.Stdin)
	if llm, err := llmFromEnv(); err == nil {
		r.llm = llm
		r.provider = llm.Provider
		r.model = llm.Model
	}
	return r.loop()
}

func (r *repl) prompt() string {
	return amber + "❯ " + reset + bold + "fenc" + reset + dim + "  " + r.root + "  " + reset
}

func (r *repl) rule() {
	fmt.Fprintln(r.out, dim+"────────────────────────────────────────────────────────"+reset)
}

func (r *repl) loop() int {
	fmt.Fprintf(r.out, "%sfenc %s%s  %s·%s %s  %s·%s %s/%s%s\n",
		bold, version, reset, dim, reset, r.root, dim, reset, r.provider, r.model, reset)
	fmt.Fprintf(r.out, "%sPlain text runs the agent.  %d tools + %d skills ready — /tools, /skills, /help.  Ctrl+C cancels.%s\n", dim, 9, len(r.skills), reset)
	r.rule()

	for {
		line, err := r.lines.ReadLine(r.prompt())
		if errors.Is(err, io.EOF) {
			fmt.Fprintln(r.out)
			return 0
		}
		if errors.Is(err, errInterrupt) {
			continue
		}
		if err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
			return 1
		}
		if code := r.handle(line); code == replExit {
			return 0
		}
	}
}

// splitCommand separates a slash command from its argument. Plain input is
// treated as an agent prompt. Pure function, unit-tested.
func splitCommand(line string) (name, arg string) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "/") {
		return "run", line
	}
	line = strings.TrimPrefix(line, "/")
	if i := strings.IndexAny(line, " \t"); i >= 0 {
		return line[:i], strings.TrimSpace(line[i:])
	}
	return line, ""
}

func (r *repl) handle(line string) int {
	name, arg := splitCommand(line)
	if name == "" {
		return 0
	}
	r.rule()
	switch name {
	case "exit", "quit", "q":
		fmt.Fprintln(r.out, dim+"bye"+reset)
		return replExit

	case "help", "?":
		r.printHelp()

	case "new":
		r.session = r.sessions.Create(r.root)
		r.undoStack, r.redoStack = nil, nil
		fmt.Fprintf(r.out, "%snew session%s  %s\n", green, reset, r.session.ID)

	case "sessions":
		list := r.sessions.List()
		if len(list) == 0 {
			fmt.Fprintln(r.out, dim+"(no saved sessions)"+reset)
			break
		}
		for _, sess := range list {
			mark := " "
			if r.session != nil && sess.ID == r.session.ID {
				mark = amber + "❯" + reset
			}
			fmt.Fprintf(r.out, "  %s %s  %s  %s%d%s msgs  %s\n", mark, sess.ID, sess.Modified, dim, len(sess.Messages), reset, sess.Title)
		}

	case "resume":
		if arg == "" {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "usage: /resume <session-id>")
			break
		}
		sess, err := r.sessions.Load(arg)
		if err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
			break
		}
		r.session, r.undoStack, r.redoStack = sess, nil, nil
		fmt.Fprintf(r.out, "%sresumed%s  %s  (%d messages)\n", green, reset, sess.ID, len(sess.Messages))

	case "export":
		dest := arg
		if dest == "" {
			dest = filepath.Join(r.root, ".fenc", "sessions", r.session.ID+".json")
		}
		if err := r.sessions.Export(r.session, dest); err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
		} else {
			fmt.Fprintf(r.out, "%sexported%s  %s\n", green, reset, dest)
		}

	case "undo":
		if len(r.undoStack) == 0 {
			fmt.Fprintln(r.out, dim+"(nothing to undo)"+reset)
			break
		}
		current := turnState{messages: append([]Message{}, r.session.Messages...), after: captureWorkOrNil(r.root)}
		current.before = current.after // best-effort fallback if no prior snapshot
		r.redoStack = append(r.redoStack, current)
		prev := r.undoStack[len(r.undoStack)-1]
		r.undoStack = r.undoStack[:len(r.undoStack)-1]
		count, err := restoreWork(r.root, prev.before)
		r.session.Messages = prev.messages
		_ = r.sessions.Save(r.session)
		if err != nil {
			fmt.Fprintln(r.errOut, red+"undo warning:"+reset, err)
		} else {
			fmt.Fprintf(r.out, "%sundone%s  %s%d%s file(s) restored, %d conversation turn(s) reverted\n", amber, reset, green, count, reset, len(prev.messages)/2)
		}

	case "redo":
		if len(r.redoStack) == 0 {
			fmt.Fprintln(r.out, dim+"(nothing to redo)"+reset)
			break
		}
		r.undoStack = append(r.undoStack, turnState{
			messages: append([]Message{}, r.session.Messages...), before: captureWorkOrNil(r.root),
		})
		next := r.redoStack[len(r.redoStack)-1]
		r.redoStack = r.redoStack[:len(r.redoStack)-1]
		count, err := restoreWork(r.root, next.after)
		r.session.Messages = next.messages
		_ = r.sessions.Save(r.session)
		if err != nil {
			fmt.Fprintln(r.errOut, red+"redo warning:"+reset, err)
		} else {
			fmt.Fprintf(r.out, "%sredone%s  %s%d%s file(s) restored\n", green, reset, green, count, reset)
		}

	case "editor":
		editor := os.Getenv("VISUAL")
		if editor == "" {
			editor = os.Getenv("EDITOR")
		}
		if editor == "" {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "set VISUAL or EDITOR")
			break
		}
		seed := arg
		if seed == "" && len(r.session.Messages) > 0 {
			seed = r.session.Messages[len(r.session.Messages)-1].Content
		}
		f, err := os.CreateTemp("", "fenc-editor-*.md")
		if err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
			break
		}
		name := f.Name()
		_, _ = f.WriteString(seed)
		_ = f.Close()
		cmd := exec.Command(editor, name)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, r.out, r.errOut
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
			_ = os.Remove(name)
			break
		}
		data, _ := os.ReadFile(name)
		_ = os.Remove(name)
		if text := strings.TrimSpace(string(data)); text != "" {
			r.chat(text)
		}

	case "btw":
		if arg == "" {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "usage: /btw <question>")
			break
		}
		if r.llm == nil || r.llm.BaseURL == "" || r.llm.APIKey == "" {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "LLM not configured")
			break
		}
		msgs := []Message{{Role: "system", Content: "Answer briefly using only the conversation context given. Do not modify files."}}
		msgs = append(msgs, append([]Message{}, r.session.Messages...)...)
		msgs = append(msgs, Message{Role: "user", Content: arg})
		res, err := r.llm.ChatStream(context.Background(), msgs, nil, nil)
		if err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
		} else {
			fmt.Fprintf(r.out, "%sbtw%s  %s\n", cyan, reset, res.Content)
			fmt.Fprintln(r.out, dim+"(side question — not added to the session)"+reset)
		}

	case "reload":
		r.todos = NewTodoStore(r.root)
		if llm, err := llmFromEnv(); err == nil {
			r.llm = llm
			r.provider, r.model = llm.Provider, llm.Model
		}
		fmt.Fprintln(r.out, green+"reloaded"+reset, dim+"(env, provider, model, todos)"+reset)

	case "mcps":
		fmt.Fprintf(r.out, "%smcp client%s  %s%s%s\n", dim, reset, cyan, "host-go/mcp.go (stdio JSON-RPC 2.0)", reset)
		fmt.Fprintf(r.out, "%smcp server%s  %s%s%s\n", dim, reset, cyan, "fenc mcp (FENC_YES=1 enables apply_patch/exec_cmd)", reset)

	case "agent":
		roles := map[string]string{"build": "", "review": roleReview, "plan": rolePlan, "explain": roleExplain}
		if arg == "" {
			names := []string{"build", "review", "plan", "explain"}
			for _, n := range names {
				mark := " "
				if n == r.agentRole {
					mark = amber + "❯" + reset
				}
				fmt.Fprintf(r.out, "  %s %s\n", mark, n)
			}
			break
		}
		prompt, ok := roles[arg]
		if !ok {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "unknown agent role:", arg)
			break
		}
		r.agentRole = arg
		if prompt == "" {
			prompt = systemPrompt()
		}
		r.system = prompt
		fmt.Fprintf(r.out, "%sagent%s  %s%s%s\n", dim, reset, green, r.agentRole, reset)

	case "clear":
		fmt.Fprint(r.out, "\x1b[2J\x1b[H")

	case "version":
		fmt.Fprintf(r.out, "fenc %s\n", version)

	case "root":
		if arg == "" {
			fmt.Fprintf(r.out, "%sroot%s  %s\n", dim, reset, r.root)
		} else if st, err := os.Stat(arg); err != nil || !st.IsDir() {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "not a directory:", arg)
		} else {
			r.root = arg
			r.todos = NewTodoStore(r.root)
			r.sessions = NewSessionStore(r.root)
			r.session = r.sessions.Create(r.root)
			r.undoStack, r.redoStack = nil, nil
			r.skills = loadSkills(r.root)
			r.activeSkills = nil
			r.provider = detectProvider().Name
			r.skills = loadSkills(r.root)
			fmt.Fprintf(r.out, "%sroot%s  %s%s%s\n", dim, reset, green, r.root, reset)
		}

	case "yes":
		switch arg {
		case "on", "1", "true":
			r.yes = true
		case "off", "0", "false":
			r.yes = false
		case "":
			fmt.Fprintf(r.out, "%sconfirmation%s  %v\n", dim, reset, !r.yes)
		default:
			fmt.Fprintln(r.errOut, red+"error:"+reset, "usage: /yes on|off")
		}

	case "provider":
		if arg == "" {
			fmt.Fprintf(r.out, "%sprovider%s  %s  (%s)\n", dim, reset, r.provider, strings.Join(providerNames(), ", "))
			break
		}
		p, ok := findProvider(arg)
		if !ok {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "unknown provider:", arg, "— see /provider")
			break
		}
		key := keyOverride()
		if key == "" && p.EnvKey != "" {
			key = os.Getenv(p.EnvKey)
		}
		if key == "" && p.EnvKey == "GEMINI_API_KEY" {
			key = os.Getenv("GOOGLE_API_KEY")
		}
		if key == "" && !p.NoKey {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "set", p.EnvKey, "before switching to", p.Name)
			break
		}
		base := baseOverride()
		if base == "" {
			base = p.BaseURL
		}
		r.provider, r.model = p.Name, p.DefaultModel
		if r.llm != nil {
			r.llm.Provider, r.llm.Protocol = p.Name, p.Protocol
			r.llm.BaseURL, r.llm.APIKey, r.llm.Model = base, key, p.DefaultModel
		}
		fmt.Fprintf(r.out, "%sprovider%s  %s%s%s  %smodel%s %s\n", dim, reset, green, r.provider, reset, dim, reset, r.model)

	case "models":
		name := arg
		if name == "" {
			name = r.provider
		}
		// live models for local servers
		for _, srv := range localServers(r.root) {
			if srv.Name == name {
				ok, models, err := probeLocal(context.Background(), srv)
				if err != nil || !ok {
					fmt.Fprintln(r.errOut, red+"error:"+reset, "local server unreachable:", srv.BaseURL)
				} else {
					fmt.Fprintf(r.out, "%s%s%s  %s(%s)%s\n", bold, srv.Name, reset, dim, srv.BaseURL, reset)
					for _, m := range models {
						mark := " "
						if m == r.model {
							mark = amber + "❯" + reset
						}
						fmt.Fprintf(r.out, "  %s %s\n", mark, m)
					}
				}
				break
			}
		}
		if name != "local" && name != "ollama" && name != "lmstudio" && name != "custom" {
			p, ok := findProvider(name)
			if !ok {
				fmt.Fprintln(r.errOut, red+"error:"+reset, "unknown provider:", name)
				break
			}
			fmt.Fprintf(r.out, "%s%s%s %s(%s)%s\n", bold, p.DisplayName, reset, dim, p.Protocol, reset)
			for _, m := range p.Models {
				mark := " "
				if m == r.model && name == r.provider {
					mark = amber + "❯" + reset
				}
				fmt.Fprintf(r.out, "  %s %s\n", mark, m)
			}
		}

	case "local":
		switch {
		case arg == "" || arg == "list":
			fmt.Fprint(r.out, localStatus(context.Background(), r.root))
			if cfg, err := loadLocalConfig(r.root); err == nil {
				fmt.Fprintf(r.out, "%sselected%s  %s/%s  %s\n", green, reset, cfg.Provider, cfg.Model, cfg.BaseURL)
			} else {
				fmt.Fprintln(r.out, dim+"(no local model selected — /local use <model>)"+reset)
			}
		case arg == "off":
			_ = os.Remove(localConfigPath(r.root))
			r.provider, r.model = "openai", detectProvider().DefaultModel
			fmt.Fprintln(r.out, amber+"local off"+reset)

		case strings.HasPrefix(arg, "use "):
			model := strings.TrimSpace(strings.TrimPrefix(arg, "use "))
			found := false
			for _, srv := range localServers(r.root) {
				ok, models, _ := probeLocal(context.Background(), srv)
				if !ok {
					continue
				}
				for _, m := range models {
					if m != model {
						continue
					}
					base := strings.TrimRight(srv.BaseURL, "/")
					if !strings.HasSuffix(base, "/v1") {
						base += "/v1"
					}
					cfg := LocalConfig{Provider: srv.Name, BaseURL: base, Model: model}
					if err := saveLocalConfig(r.root, cfg); err != nil {
						fmt.Fprintln(r.errOut, red+"error:"+reset, err)
					} else {
						r.provider, r.model = "local", model
						if r.llm != nil {
							r.llm.Provider, r.llm.Protocol, r.llm.BaseURL, r.llm.Model, r.llm.APIKey = "local", "openai", base, model, ""
						}
						fmt.Fprintf(r.out, "%slocal model%s  %s%s%s  %s\n", green, reset, green, model, reset, base)
					}
					found = true
					break
				}
			}
			if !found {
				fmt.Fprintln(r.errOut, red+"error:"+reset, "model not found on any reachable local server — /local list")
			}

		default:
			fmt.Fprintln(r.errOut, red+"error:"+reset, "usage: /local [list|use <model>|off]")
		}

	case "model":
		if arg == "" {
			fmt.Fprintf(r.out, "%smodel%s  %s\n", dim, reset, r.model)
		} else {
			r.model = arg
			if r.llm != nil {
				r.llm.Model = arg
			}
			fmt.Fprintf(r.out, "%smodel%s  %s%s%s\n", dim, reset, green, r.model, reset)
		}

	case "todos":
		items := r.todos.List()
		if len(items) == 0 {
			fmt.Fprintf(r.out, "%s(no todos) — the agent can add them with update_todos%s\n", dim, reset)
			break
		}
		for _, it := range items {
			mark := dim + "[ ]" + reset
			switch it.Status {
			case "completed":
				mark = green + "[x]" + reset
			case "in_progress":
				mark = amber + "[~]" + reset
			}
			fmt.Fprintf(r.out, "  %s %2d. %s%s\n", mark, it.ID, it.Content, reset)
		}
		fmt.Fprintf(r.out, "%s%s%s\n", dim, r.todos.Path(), reset)

	case "tools":
		fmt.Fprintf(r.out, "%stool%s        %sconfirmation%s\n", dim, dim, dim, reset)
		for _, row := range [][2]string{
			{"search_symbol", "no"}, {"apply_patch", "yes"}, {"exec_cmd", "yes"},
			{"update_todos", "no"}, {"read_file", "no"}, {"write_file", "yes"},
			{"list_files", "no"}, {"web_fetch", "no"}, {"load_skill", "no"},
		} {
			c := cyan
			if row[1] == "yes" {
				c = amber
			}
			fmt.Fprintf(r.out, "%s%-14s%s  %s%s%s\n", c, row[0], reset, c, row[1], reset)
		}
		fmt.Fprintln(r.out, dim+"(MCP tools available via fenc mcp / host-go/mcp.go)"+reset)

	case "skills":
		if len(r.skills) == 0 {
			fmt.Fprintln(r.out, dim+"(no skills)"+reset)
			break
		}
		for _, sk := range r.skills {
			mark := " "
			for _, active := range r.activeSkills {
				if active == sk.Name {
					mark = amber + "❯" + reset
				}
			}
			origin := dim + "user" + reset
			if sk.Builtin {
				origin = dim + "builtin" + reset
			}
			fmt.Fprintf(r.out, "  %s %-14s %-9s %s\n", mark, sk.Name, origin, sk.Description)
		}
		fmt.Fprintln(r.out, dim+"Add your own: <root>/.fenc/skills/<name>/SKILL.md"+reset)

	case "skill":
		if arg == "" {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "usage: /skill <name>  (toggle active)")
			break
		}
		sk, ok := findSkill(r.skills, arg)
		if !ok {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "unknown skill:", arg, "— /skills lists them")
			break
		}
		wasActive := false
		kept := make([]string, 0, len(r.activeSkills))
		for _, n := range r.activeSkills {
			if n == arg {
				wasActive = true
			} else {
				kept = append(kept, n)
			}
		}
		if wasActive {
			r.activeSkills = kept
			fmt.Fprintf(r.out, "%sdeactivated%s  %s\n", dim, reset, sk.Name)
		} else {
			r.activeSkills = append(kept, sk.Name)
			fmt.Fprintf(r.out, "%sactivated%s  %s  %s\n", green, reset, sk.Name, sk.Description)
		}

	case "status":
		confirm := "on"
		if r.yes {
			confirm = "off (auto-confirm)"
		}
		fmt.Fprintf(r.out, "%sroot%s      %s\n", dim, reset, r.root)
		fmt.Fprintf(r.out, "%sprovider%s  %s\n", dim, reset, r.provider)
		fmt.Fprintf(r.out, "%smodel%s     %s\n", dim, reset, r.model)
		fmt.Fprintf(r.out, "%sconfirm%s   %s\n", dim, reset, confirm)
		fmt.Fprintf(r.out, "%stools%s     %d\n", dim, reset, 4)
		fmt.Fprintf(r.out, "%stodos%s     %d  %s\n", dim, reset, len(r.todos.List()), r.todos.Path())

	case "history":
		if len(r.history) == 0 {
			fmt.Fprintln(r.out, dim+"(empty)"+reset)
			break
		}
		for i, h := range r.history {
			fmt.Fprintf(r.out, "%s%2d%s  %s\n", dim, i+1, reset, h)
		}

	case "search":
		res, err := bridge.SearchSymbol(r.root, arg)
		if err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
		} else if res == "" {
			fmt.Fprintln(r.out, dim+"(no matches)"+reset)
		} else {
			fmt.Fprint(r.out, res)
		}

	case "exec":
		if arg == "" {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "usage: /exec <cmd>")
		} else if out, err := bridge.ExecCmd(r.root, arg, 30_000); err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
		} else {
			fmt.Fprintf(r.out, "%sexit%s %d%s  %stimed_out%s %v\n", dim, reset, out.ExitCode, reset, dim, reset, out.TimedOut)
			fmt.Fprint(r.out, out.Stdout)
			if out.Stderr != "" {
				fmt.Fprintln(r.errOut, red+"stderr:"+reset)
				fmt.Fprint(r.errOut, out.Stderr)
			}
		}

	case "stream":
		if arg == "" {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "usage: /stream <cmd>")
		} else if out, err := bridge.ExecCmdStream(r.root, arg, 30_000, func(line string) {
			fmt.Fprintf(r.out, "%s│%s %s\n", dim, reset, line)
		}); err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
		} else if out.ExitCode != 0 {
			fmt.Fprintln(r.errOut, red+"exit"+reset, out.ExitCode, out.Stderr)
		}

	case "patch":
		file, diffPath := arg, ""
		if i := strings.IndexAny(arg, " \t"); i >= 0 {
			file, diffPath = arg[:i], strings.TrimSpace(arg[i:])
		}
		if file == "" {
			fmt.Fprintln(r.errOut, red+"error:"+reset, "usage: /patch <file> [diff-file]")
			break
		}
		var diff []byte
		var err error
		if diffPath != "" {
			diff, err = os.ReadFile(diffPath)
		} else {
			diff, err = io.ReadAll(os.Stdin)
		}
		if err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
		} else if res, err := bridge.ApplyPatch(r.root, file, string(diff)); err != nil {
			fmt.Fprintln(r.errOut, red+"error:"+reset, err)
		} else {
			fmt.Fprintf(r.out, "%s%sapplied%s\n", green, bold, reset)
			fmt.Fprint(r.out, res.DiffPreview)
		}

	case "run":
		r.chat(arg)

	default:
		fmt.Fprintf(r.errOut, "%sunknown command%s /%s — %s/help%s\n", red, reset, name, dim, reset)
	}
	return 0
}

func (r *repl) chat(prompt string) int {
	if prompt == "" {
		fmt.Fprintln(r.out, dim+"usage: /run <prompt> (or just type a prompt)"+reset)
		return 0
	}
	if r.llm == nil || r.llm.BaseURL == "" || r.llm.APIKey == "" {
		fmt.Fprintln(r.errOut, red+"error:"+reset, "LLM not configured — set FENC_LLM_BASE_URL + FENC_LLM_API_KEY")
		return 1
	}
	before := captureWorkOrNil(r.root)
	r.undoStack = append(r.undoStack, turnState{messages: append([]Message{}, r.session.Messages...), before: before})
	r.redoStack = nil
	effective, attached := expandAttachments(r.root, prompt)
	if len(attached) > 0 {
		fmt.Fprintf(r.out, "%sattached%s  %s\n", cyan, reset, strings.Join(attached, ", "))
	}
	ag := &Agent{
		LLM:          r.llm,
		Root:         r.root,
		WorkDir:      r.root,
		Confirm:      r.confirm,
		Todos:        r.todos,
		History:      r.session.Messages,
		System:       r.system,
		LocalTools:   true,
		Skills:       r.skills,
		ActiveSkills: r.activeSkills,
		OnStep: func(step string) {
			fmt.Fprintf(r.out, "\n%s→%s %s\n", dim, reset, step)
		},
	}
	answer, err := ag.Run(context.Background(), effective)
	if err != nil {
		fmt.Fprintln(r.errOut, red+"error:"+reset, err)
		return 1
	}
	fmt.Fprintln(r.out)
	if n := len(r.undoStack); n > 0 {
		r.undoStack[n-1].after = captureWorkOrNil(r.root)
	}
	fmt.Fprintf(r.out, "%s%s%s\n", bold, answer, reset)
	r.session.Messages = append(r.session.Messages,
		Message{Role: "user", Content: prompt},
		Message{Role: "assistant", Content: answer})
	if err := r.sessions.Save(r.session); err != nil {
		fmt.Fprintln(r.errOut, dim+"session not saved:"+reset, err)
	}
	return 0
}

func (r *repl) confirm(tool, args string) bool {
	if r.yes {
		return true
	}
	fmt.Fprintf(r.out, "%s?%s Allow %s%s%s(%s)? %s[y/N]%s ", amber, reset, cyan, tool, reset, args, dim, reset)
	line, err := r.lines.ReadLine("")
	if err != nil {
		return false
	}
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes"
}

func (r *repl) printHelp() {
	fmt.Fprint(r.out, `fenc shell — commands

  <text>              send prompt to the agent (ReAct loop)
  /run <prompt>       same as plain text
  /new                start a new session
  /sessions           list saved sessions
  /resume <id>        resume a session
  /undo /redo         revert/restore files AND the last conversation turn
  @file               attach a file to a prompt (@src/a.go#20-45 for a range)
  /export [path]      export the current session as JSON
  /btw <question>     side question using session context (not saved)
  /editor [text]      edit a prompt in $VISUAL/$EDITOR and send it
  /agent [role]       build | review | plan | explain
  /reload             reload env, provider, model, todos
  /mcps               show MCP client + server
  /todos              show AI todo list (<root>/.fenc/todos.json)
  /tools              show starting tools + confirmation policy
  /skills             list skills (built-in + .fenc/skills/*/SKILL.md)
  /skill <name>       toggle a skill into the system prompt
  /status             root, model, confirmation, tool/todo counts
  /history            command history
  /search <regex>     ignore-aware code search (Rust)
  /exec <cmd>         sandboxed command, 30s timeout (Zig)
  /stream <cmd>       same, printed line by line in real time
  /patch <file> [df]  apply unified diff; reads stdin if [df] omitted
  /local [list|use <model>|off]  discover/select a local AI model
  /provider [name]    switch/list LLM provider (openai, anthropic, gemini, ...)
  /models [provider]  list models for a provider
  /root [dir]         show or change workspace root
  /model [id]         show or change LLM model
  /yes on|off         auto-confirm risky tools (careful)
  /clear              clear screen
  /version            version
  /exit               leave the shell

  ↑/↓ history   ←/→ cursor   Enter send
  Ctrl+J / Shift+Enter newline   @path attach   Ctrl+C cancel   Ctrl+D exit
`)
}

// Built-in agent roles (system prompt overrides, /agent).
const (
	roleReview  = "You are a code reviewer. Inspect code and diffs, identify concrete bugs, risks and edge cases. Do not edit files unless explicitly asked. Report findings with file:line references."
	rolePlan    = "You are a planning agent. Break the user's goal into ordered steps, note risks and dependencies, and update the todo list with update_todos. Do not edit files."
	roleExplain = "You are a code explainer. Read the codebase with search_symbol, then explain clearly with concrete references. Do not edit files."
)
