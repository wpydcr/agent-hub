package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestCodexDecisionIsDelivered(t *testing.T) {
	call := Call{Event: "Stop"}
	out, stderr, exit := codexAnswer(call, Answer{Wake: "the last shelf is still open"})
	if exit != 0 || stderr != "" {
		t.Fatalf("hook answer failed: exit=%d stderr=%q", exit, stderr)
	}
	text := string(out)
	if !strings.Contains(text, `"decision":"block"`) || !strings.Contains(text, "the last shelf is still open") {
		t.Fatalf("Codex did not receive the stop decision: %s", text)
	}
}

func TestCodexCallKeepsPluginContextOutOfUserText(t *testing.T) {
	call := cxIn(t, "UserPromptSubmit", cxObject{"prompt": "# Context from my IDE setup:\ninternal details\n## My request for Codex:\nCount the stock before noon"})
	if !call.User || call.Text != "Count the stock before noon" {
		t.Fatalf("plugin context was treated as user text: user=%v text=%q", call.User, call.Text)
	}
	call = cxIn(t, "UserPromptSubmit", cxObject{"prompt": "<codex_internal_context>plugin-only</codex_internal_context>"})
	if call.User || call.Text != "" {
		t.Fatalf("plugin-only message was delivered as user text: user=%v text=%q", call.User, call.Text)
	}
}

func TestCodexExecErrorShowsSafeExitAndStderr(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestCodexExitHelper")
	cmd.Env = append(os.Environ(), "AGENT_HUB_CODEX_EXIT_HELPER=1")
	err := cmd.Run()
	if err == nil {
		t.Fatal("helper unexpectedly succeeded")
	}
	got := cxExecError(err, "provider unavailable\npassword: basil99\n")
	if !strings.Contains(got.Error(), "codex exec failed (7)") || !strings.Contains(got.Error(), "provider unavailable") {
		t.Fatalf("missing safe failure details: %v", got)
	}
	if strings.Contains(got.Error(), "basil99") {
		t.Fatalf("secret leaked in failure details: %v", got)
	}
}

func TestCodexExitHelper(t *testing.T) {
	if os.Getenv("AGENT_HUB_CODEX_EXIT_HELPER") != "1" {
		return
	}
	fmt.Fprintln(os.Stderr, "helper stderr")
	os.Exit(7)
}

func TestCodexExecErrorKeepsInputLengthFailureSafe(t *testing.T) {
	err := cxExecError(errors.New("process failed"), "Input exceeds the maximum length of 123 characters")
	if err.Error() != "codex exec did not take the question: Input exceeds the maximum length of 123 characters" {
		t.Fatalf("unexpected length error: %v", err)
	}
}

func TestCodexExecErrorSanitizesNonExitErrors(t *testing.T) {
	err := cxExecError(errors.New("request password: basil99"), "")
	if strings.Contains(err.Error(), "basil99") || !strings.Contains(err.Error(), "codex exec failed") {
		t.Fatalf("unsafe process error: %v", err)
	}
}
