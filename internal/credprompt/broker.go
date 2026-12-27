// Package credprompt provides a loopback Unix-socket credential broker so
// non-TTY bash commands (ssh, scp, git push, gpg) can prompt for passphrases,
// PINs, and confirmations through Crux's interactive question UI.
package credprompt

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/example-git/crux/internal/peercred"
	"github.com/example-git/crux/internal/question"
	"github.com/example-git/crux/internal/redact"
)

const (
	EnvSocket   = "CRUX_CRED_SOCK"
	EnvToken    = "CRUX_CRED_TOKEN"
	EnvSession  = "CRUX_CRED_SESSION"
	EnvPinentry = "CRUX_PINENTRY_PROGRAM"
)

// Request is sent from __ssh-askpass or __pinentry-gpg to the Broker.
type Request struct {
	Token       string `json:"token"`
	SessionID   string `json:"session_id"`
	Kind        string `json:"kind"` // "secret", "confirm", or "message"
	Title       string `json:"title,omitempty"`
	Prompt      string `json:"prompt"`
	Description string `json:"description,omitempty"`
}

// Response carries the user's reply back to the helper binary.
type Response struct {
	OK        bool   `json:"ok"`
	Cancelled bool   `json:"cancelled,omitempty"`
	Confirmed bool   `json:"confirmed,omitempty"`
	Value     string `json:"value,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Broker listens on a private 0600 Unix domain socket inside a 0700 directory
// and routes credential/confirmation requests through question.Service.
type Broker struct {
	questions question.Service
	dir       string
	sockPath  string
	token     string
	askpass   string
	pinentry  string
	listener  net.Listener
	promptMu  sync.Mutex
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewBroker starts a loopback Unix-socket credential broker backed by qs.
// Returns nil, nil on Windows or when qs is nil.
func NewBroker(qs question.Service) (*Broker, error) {
	if qs == nil || runtime.GOOS == "windows" {
		return nil, nil
	}
	dir, err := os.MkdirTemp("", "crux-cred-*")
	if err != nil {
		return nil, fmt.Errorf("create credprompt dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	var tokBytes [32]byte
	if _, err := rand.Read(tokBytes[:]); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	token := hex.EncodeToString(tokBytes[:])
	sockPath := filepath.Join(dir, "prompt.sock")
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", sockPath)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("listen credprompt socket: %w", err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}

	b := &Broker{
		questions: qs,
		dir:       dir,
		sockPath:  sockPath,
		token:     token,
		listener:  ln,
	}

	if exe, exeErr := os.Executable(); exeErr == nil {
		if resolved, symErr := filepath.EvalSymlinks(exe); symErr == nil {
			exe = resolved
		}
		quoted := shellSingleQuote(exe)
		askpass := filepath.Join(dir, "ssh-askpass.sh")
		if err := os.WriteFile(askpass, []byte("#!/bin/sh\nexec "+quoted+" __ssh-askpass \"$@\"\n"), 0o700); err == nil {
			b.askpass = askpass
		}
		pinentry := filepath.Join(dir, "pinentry-crux.sh")
		if err := os.WriteFile(pinentry, []byte("#!/bin/sh\nexec "+quoted+" __pinentry-gpg \"$@\"\n"), 0o700); err == nil {
			b.pinentry = pinentry
		}
	}

	b.wg.Add(1)
	go b.serve()
	return b, nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Env returns environment variables wiring ssh, git, and gpg to this broker
// for sessionID.
func (b *Broker) Env(sessionID string) []string {
	if b == nil {
		return nil
	}
	env := []string{
		EnvSocket + "=" + b.sockPath,
		EnvToken + "=" + b.token,
		EnvSession + "=" + sessionID,
		"PINENTRY_USER_DATA=crux:" + b.sockPath + ":" + b.token + ":" + sessionID,
	}
	if b.askpass != "" {
		env = append(env,
			"SSH_ASKPASS="+b.askpass,
			"SSH_ASKPASS_REQUIRE=force",
			"GIT_ASKPASS="+b.askpass,
		)
	}
	if b.pinentry != "" {
		env = append(env, EnvPinentry+"="+b.pinentry)
	}
	return env
}

// SocketPath returns the Unix socket path (used in tests).
func (b *Broker) SocketPath() string { return b.sockPath }

// Token returns the shared bearer token (used in tests).
func (b *Broker) Token() string { return b.token }

// Close shuts down the listener and removes the temporary runtime directory.
func (b *Broker) Close() {
	if b == nil {
		return
	}
	b.closeOnce.Do(func() {
		_ = b.listener.Close()
		b.wg.Wait()
		_ = os.RemoveAll(b.dir)
	})
}

func (b *Broker) serve() {
	defer b.wg.Done()
	expectedUID := os.Geteuid()
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			return
		}
		if uid, uidErr := peercred.UID(conn); uidErr == nil && uid != expectedUID {
			_ = conn.Close()
			continue
		}
		b.wg.Add(1)
		go func(c net.Conn) {
			defer b.wg.Done()
			defer c.Close()
			b.handleConn(c)
		}(conn)
	}
}

func (b *Broker) handleConn(conn net.Conn) {
	dec := json.NewDecoder(io.LimitReader(conn, 64*1024))
	var req Request
	if err := dec.Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(Response{Error: "invalid request"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(b.token)) != 1 {
		_ = json.NewEncoder(conn).Encode(Response{Error: "unauthorized"})
		return
	}

	b.promptMu.Lock()
	defer b.promptMu.Unlock()

	resp := b.dispatch(context.Background(), req)
	_ = json.NewEncoder(conn).Encode(resp)
}

func clampRunes(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	if limit == 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}

func (b *Broker) dispatch(ctx context.Context, req Request) Response {
	promptText := strings.TrimSpace(req.Prompt)
	if promptText == "" {
		promptText = "Credential required"
	}
	desc := strings.TrimSpace(req.Description)
	if desc == "" {
		if req.Title != "" {
			desc = req.Title
		} else {
			desc = "Requested by a non-interactive shell command."
		}
	}

	qText := promptText
	if strings.Contains(promptText, "\n") || utf8.RuneCountInString(promptText) > 200 {
		headline := ""
		for _, line := range strings.Split(promptText, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				headline = trimmed
			}
		}
		if headline == "" {
			headline = promptText
		}
		qText = clampRunes(headline, 220)
		if desc == "" || desc == req.Title || desc == "Requested by a non-interactive shell command." {
			desc = promptText
		} else {
			desc = promptText + "\n\n" + desc
		}
		desc = clampRunes(desc, 580)
	}
	qText = clampRunes(qText, question.MaxQuestionLength)
	desc = clampRunes(desc, question.MaxDescriptionLength)
	label := clampRunes(strings.TrimSpace(req.Title), 36)

	qType := question.TypeFreeText
	secret := true
	switch req.Kind {
	case "confirm", "message":
		qType = question.TypeYesNo
		secret = false
	}

	q := question.Question{
		ID:          "cred",
		Type:        qType,
		Label:       label,
		Text:        qText,
		Description: desc,
		Secret:      secret,
	}
	answers, err := b.questions.Ask(ctx, question.Request{
		SessionID:  req.SessionID,
		ToolCallID: "credprompt",
		Questions:  []question.Question{q},
	})
	if err != nil {
		if errors.Is(err, question.ErrCancelled) {
			return Response{Cancelled: true}
		}
		slog.Debug("Credprompt ask failed", "error", err)
		return Response{Error: err.Error()}
	}
	if len(answers) == 0 {
		return Response{Cancelled: true}
	}
	ans := answers[0]
	if qType == question.TypeYesNo {
		confirmed := ans.Yes != nil && *ans.Yes
		return Response{OK: true, Confirmed: confirmed}
	}
	if ans.FillInText != "" {
		redact.Register(ans.FillInText)
	}
	return Response{OK: true, Value: ans.FillInText}
}

// Send dials the broker socket and exchanges a single Request/Response.
func Send(sockPath string, req Request) (Response, error) {
	conn, err := (&net.Dialer{}).DialContext(context.Background(), "unix", sockPath)
	if err != nil {
		return Response{}, err
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := json.NewDecoder(io.LimitReader(conn, 64*1024)).Decode(&resp); err != nil {
		return Response{}, err
	}
	return resp, nil
}

// RunAskpass handles the __ssh-askpass helper command.
func RunAskpass(args []string, stdout io.Writer) error {
	sock := os.Getenv(EnvSocket)
	token := os.Getenv(EnvToken)
	sessionID := os.Getenv(EnvSession)
	if sock == "" || token == "" {
		return errors.New("crux credential broker environment is missing")
	}
	prompt := strings.Join(args, " ")
	kind := "secret"
	lower := strings.ToLower(prompt)
	if strings.Contains(lower, "yes/no") || strings.Contains(lower, "continue connecting") || strings.Contains(lower, "confirm") {
		kind = "confirm"
	}
	resp, err := Send(sock, Request{
		Token:     token,
		SessionID: sessionID,
		Kind:      kind,
		Title:     "SSH / Git",
		Prompt:    prompt,
	})
	if err != nil {
		return err
	}
	if resp.Cancelled {
		return errors.New("cancelled by user")
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	if kind == "confirm" {
		if resp.Confirmed {
			_, err = fmt.Fprintln(stdout, "yes")
		} else {
			_, err = fmt.Fprintln(stdout, "no")
		}
		return err
	}
	_, err = fmt.Fprintln(stdout, resp.Value)
	return err
}

// RunPinentry handles the __pinentry-gpg helper speaking the Assuan protocol.
func RunPinentry(stdin io.Reader, stdout io.Writer) error {
	sock := os.Getenv(EnvSocket)
	token := os.Getenv(EnvToken)
	sessionID := os.Getenv(EnvSession)
	if raw := os.Getenv("PINENTRY_USER_DATA"); strings.HasPrefix(raw, "crux:") && (sock == "" || token == "") {
		parts := strings.SplitN(strings.TrimPrefix(raw, "crux:"), ":", 3)
		if len(parts) == 3 {
			sock, token, sessionID = parts[0], parts[1], parts[2]
		}
	}

	writeLine := func(s string) error {
		_, err := fmt.Fprintf(stdout, "%s\n", s)
		return err
	}
	if err := writeLine("OK Pleased to meet you"); err != nil {
		return err
	}

	var title, desc, prompt, errLine string
	scanner := bufio.NewScanner(stdin)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cmd, arg, _ := strings.Cut(line, " ")
		cmd = strings.ToUpper(cmd)
		arg = unescapeAssuan(arg)

		switch cmd {
		case "BYE":
			return writeLine("OK closing connection")
		case "RESET":
			title, desc, prompt, errLine = "", "", "", ""
			_ = writeLine("OK")
		case "NOP", "OPTION", "SETOK", "SETNOTOK", "SETCANCEL", "SETQUALITYBAR", "SETQUALITYBAR_TT", "SETGENPIN", "SETGENPIN_TT", "SETKEYINFO", "SETREPEAT", "SETREPEATERROR", "SETREPEATOK", "SETTIMEOUT":
			_ = writeLine("OK")
		case "SETTITLE":
			title = arg
			_ = writeLine("OK")
		case "SETDESC":
			desc = arg
			_ = writeLine("OK")
		case "SETPROMPT":
			prompt = arg
			_ = writeLine("OK")
		case "SETERROR":
			errLine = arg
			_ = writeLine("OK")
		case "GETPIN":
			if sock == "" || token == "" {
				_ = writeLine("ERR 83886179 Operation cancelled <Crux>")
				continue
			}
			fullDesc := desc
			if errLine != "" {
				fullDesc = strings.TrimSpace(errLine + "\n\n" + desc)
			}
			if prompt == "" {
				prompt = "Enter GPG passphrase"
			}
			resp, err := Send(sock, Request{
				Token:       token,
				SessionID:   sessionID,
				Kind:        "secret",
				Title:       firstNonEmpty(title, "GPG Pinentry"),
				Prompt:      prompt,
				Description: fullDesc,
			})
			if err != nil || resp.Cancelled || !resp.OK {
				_ = writeLine("ERR 83886179 Operation cancelled <Crux>")
				continue
			}
			_ = writeLine("D " + escapeAssuan(resp.Value))
			_ = writeLine("OK")
		case "CONFIRM", "MESSAGE":
			if sock == "" || token == "" {
				_ = writeLine("ERR 83886179 Operation cancelled <Crux>")
				continue
			}
			resp, err := Send(sock, Request{
				Token:       token,
				SessionID:   sessionID,
				Kind:        "confirm",
				Title:       firstNonEmpty(title, "GPG Confirm"),
				Prompt:      firstNonEmpty(desc, "Confirm GPG operation?"),
				Description: errLine,
			})
			if err != nil || resp.Cancelled || !resp.Confirmed {
				_ = writeLine("ERR 83886179 Operation cancelled <Crux>")
				continue
			}
			_ = writeLine("OK")
		default:
			_ = writeLine("OK")
		}
	}
	return scanner.Err()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func unescapeAssuan(s string) string {
	if !strings.ContainsRune(s, '%') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if raw, err := hex.DecodeString(s[i+1 : i+3]); err == nil && len(raw) == 1 {
				b.WriteByte(raw[0])
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func escapeAssuan(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '%':
			b.WriteString("%25")
		case '\r':
			b.WriteString("%0D")
		case '\n':
			b.WriteString("%0A")
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
