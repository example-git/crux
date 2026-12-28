package credprompt

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"github.com/example-git/crux/internal/question"
	"github.com/stretchr/testify/require"
)

func TestBrokerAskpassAndPinentry(t *testing.T) {
	qs := question.NewService()
	broker, err := NewBroker(qs)
	require.NoError(t, err)
	if runtime.GOOS == "windows" {
		require.Nil(t, broker)
		return
	}
	require.NotNil(t, broker)
	defer broker.Close()

	events := qs.Subscribe(t.Context())
	go func() {
		for ev := range events {
			req := ev.Payload
			q := req.Questions[0]
			var ans question.Answer
			if q.Type == question.TypeYesNo {
				yes := true
				ans = question.Answer{QuestionID: q.ID, Yes: &yes}
			} else {
				require.True(t, q.Secret)
				ans = question.Answer{QuestionID: q.ID, FillInText: "s3cr3t%pass"}
			}
			_ = qs.AnswerRequest(req.ID, []question.Answer{ans})
		}
	}()

	t.Setenv(EnvSocket, broker.SocketPath())
	t.Setenv(EnvToken, broker.Token())
	t.Setenv(EnvSession, "sess-1")

	// SSH passphrase prompt.
	var out bytes.Buffer
	require.NoError(t, RunAskpass([]string{"Enter passphrase for key '/id_ed25519':"}, &out))
	require.Equal(t, "s3cr3t%pass\n", out.String())

	// SSH host-key confirmation prompt.
	out.Reset()
	require.NoError(t, RunAskpass([]string{"Are you sure you want to continue connecting (yes/no)?"}, &out))
	require.Equal(t, "yes\n", out.String())

	// Multi-line >240-char OpenSSH host-key fingerprint prompt must pass Question.Validate().
	longPrompt := strings.Join([]string{
		"The authenticity of host '[prod.internal]:2222 (10.20.30.40)' can't be established.",
		"ED25519 key fingerprint is SHA256:abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG.",
		"This key is not known by any other names.",
		"Are you sure you want to continue connecting (yes/no/[fingerprint])?",
	}, "\n")
	require.Greater(t, len(longPrompt), question.MaxQuestionLength)
	out.Reset()
	require.NoError(t, RunAskpass([]string{longPrompt}, &out))
	require.Equal(t, "yes\n", out.String())

	// GPG pinentry Assuan GETPIN + CONFIRM + BYE.
	assuanIn := strings.Join([]string{
		"SETTITLE Unlock Key",
		"SETDESC Enter%20passphrase",
		"SETPROMPT PIN:",
		"GETPIN",
		"CONFIRM",
		"BYE",
		"",
	}, "\n")
	out.Reset()
	require.NoError(t, RunPinentry(strings.NewReader(assuanIn), &out))
	got := out.String()
	require.Contains(t, got, "OK Pleased to meet you")
	require.Contains(t, got, "D s3cr3t%25pass")
	require.Contains(t, got, "OK closing connection")

	// Unauthorized token is rejected.
	resp, err := Send(broker.SocketPath(), Request{Token: "bad-token", Kind: "secret", Prompt: "x"})
	require.NoError(t, err)
	require.False(t, resp.OK)
	require.Contains(t, resp.Error, "unauthorized")
}
