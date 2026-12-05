//go:build darwin && !ios

package desktop

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"famo/internal/server"
	"famo/internal/tasks"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// pairingPrompter asks the user, one request at a time, whether a local client
// may access Famo.
type pairingPrompter struct {
	language *DisplayLanguage
	decide   func(id string, allow bool) error
	mu       sync.Mutex
}

func (p *pairingPrompter) prompt(request server.PairingRequest) {
	p.mu.Lock()
	defer p.mu.Unlock()
	answer := make(chan bool, 1)
	window := showFamo()
	dialog := application.Get().Dialog.Question().
		SetTitle(p.language.text(
			fmt.Sprintf("「%s」想要存取 Famo", request.ClientName),
			fmt.Sprintf("“%s” wants access to Famo", request.ClientName),
		)).
		SetMessage(p.message(request))
	deny := dialog.AddButton(p.language.text("拒絕", "Deny")).OnClick(func() { answer <- false })
	dialog.AddButton(p.language.text("允許", "Allow")).OnClick(func() { answer <- true })
	// Deny is the default so pressing Return can't grant access by accident.
	dialog.SetDefaultButton(deny).SetCancelButton(deny)
	if window != nil {
		dialog.AttachToWindow(window)
	}
	dialog.Show()
	var allow bool
	select {
	case allow = <-answer:
	case <-time.After(time.Until(request.ExpiresAt)):
		// The request expired; a late answer is ignored by DecidePairing.
		return
	}
	if err := p.decide(request.ID, allow); err != nil {
		log.Printf("Pairing: %v", err)
	}
	if window != nil {
		window.EmitEvent("famo:connections-changed")
	}
}

func (p *pairingPrompter) message(request server.PairingRequest) string {
	labels := map[string][2]string{
		tasks.ScopeRead:     {"讀取任務、Project 與工作區", "Read tasks, Projects, and workspaces"},
		tasks.ScopeWrite:    {"新增與編輯任務", "Create and edit tasks"},
		tasks.ScopeComplete: {"完成任務", "Complete tasks"},
	}
	var lines []string
	for _, scope := range request.Scopes {
		label := labels[scope]
		lines = append(lines, "• "+p.language.text(label[0], label[1]))
	}
	return p.language.text(
		"這個本機程式要求以下權限：\n"+strings.Join(lines, "\n")+"\n\n名稱由程式自行提供。只有在你剛啟動這個程式時才允許。之後可在「設定 → Agents」撤銷。",
		"This local client requests permission to:\n"+strings.Join(lines, "\n")+"\n\nThe client chose this name itself. Allow only if you just started it. You can revoke access in Settings → Agents.",
	)
}
