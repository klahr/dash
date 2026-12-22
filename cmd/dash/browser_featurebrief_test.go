package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// Write a feature brief on a card: the project guide's planner in its own
// sheet, with a feature's steps and topics; the card's description is the
// idea. Start puts the brief on the card and queues a task from it, linked
// to the card. On a phone, New task's Write a feature brief carries what
// was typed over as the idea, for a new card.
func TestBrowserFeatureBrief(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	var c struct{ ID string }
	h.api.must("POST", "/api/planning/cards", map[string]any{"title": "Export reports", "description": "Finance wants the reports as files.",
		"column": "ideas", "project": h.project.ID}, http.StatusCreated, &c)

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.until("open Planning", `document.querySelector("#view-planning.active")`,
		chromedp.Click(chromedp.CSS(`.nav > button[data-view=planning]`)))
	card := fmt.Sprintf(`#view-planning .pl-card[data-id=%q]`, c.ID)
	b.until("open the card", `!document.querySelector("#card-detail").hidden && !!document.querySelector("#pd-desc")`,
		chromedp.Click(chromedp.CSS(card+" .pl-open")))
	b.until("write a feature brief", `document.querySelector("#feature-sheet").open && !document.querySelector("#feature-slot #plan-work").hidden`,
		chromedp.Click(chromedp.CSS(`#pd-brief`)))
	b.waitJS("the card's words, its project, and a feature's steps", `document.querySelector("#plan-idea").value === "Finance wants the reports as files." &&
		document.querySelector("#plan-name").value === "Export reports" && document.querySelector("#plan-project").selectedOptions[0]?.textContent === "app" &&
		[...document.querySelectorAll("#plan-stepper .plan-st-title")].map((e) => e.textContent).join() === "Idea,Interview,Brief,Start" &&
		!document.querySelector("#feature-actions #plan-next").hidden && document.querySelector("#plan-card").textContent.includes("Export reports")`)
	shot(b, "feature-idea-wide")
	b.until("start the interview", interviewShows, startInterview)
	b.waitJS("a feature's question and topics, the brief beside them", `document.querySelector(".plan-q-card.is-missing:not(:disabled)") &&
		document.querySelector("#plan-live h1")?.textContent === "Fake feature" &&
		[...document.querySelectorAll(".plan-topic > span:not(.sr-only)")].map((e) => e.textContent).join().startsWith("Problem & who it's for,Behaviour & scope") &&
		document.querySelector(".plan-topic.is-done")?.textContent.includes("Behaviour")`)
	shot(b, "feature-interview-wide")
	b.clickIn(".plan-q-card .plan-chip", "Everyone", "span")
	// Sent once the card is disabled while Claude thinks (or, quick, answered):
	// a retry still waiting for Send would send the next round's, unanswered.
	answered := `document.querySelector("#plan-talk .plan-qa-a")?.textContent === "Everyone"`
	b.until("send the answer", `document.querySelector(".plan-q-card:disabled") || `+answered,
		chromedp.Click(chromedp.CSS(`.plan-compose .btn.primary:not(:disabled)`)))
	b.waitJS("the answer, sent", answered+` && !document.querySelector(".plan-q-card:disabled")`)
	b.until("review the brief", `document.querySelector("#plan-verdict.is-ready")`, chromedp.Click(chromedp.CSS(`#plan-next:not(:disabled)`)))
	b.waitJS("Next is how to start", `document.querySelector("#plan-next").textContent.trim() === "Choose how to start"`)
	b.until("choose how to start", `!document.querySelector('.plan-pane[data-step="start"]').hidden`, chromedp.Click(chromedp.CSS(`#plan-next:not(:disabled)`)))
	b.waitJS("a task by default", `document.querySelector("input[name=plan-start]:checked")?.value === "task" &&
		document.querySelector("#plan-next").textContent.trim() === "Start the task" && document.querySelector("#plan-start-summary").textContent.includes("app")`)
	shot(b, "feature-start-wide")
	b.until("start the task", `!document.querySelector("#feature-sheet").open`, chromedp.Click(chromedp.CSS(`#plan-next:not(:disabled)`)))
	b.waitJS("the card, with the brief and the task", `!document.querySelector("#card-detail").hidden && document.querySelector("#pd-desc.md h1")?.textContent === "Fake feature" &&
		document.querySelectorAll("#pd-body .pl-link").length === 1`)

	var drafts []json.RawMessage
	h.api.must("GET", "/api/plans", nil, http.StatusOK, &drafts)
	if len(drafts) != 0 {
		t.Errorf("drafts after starting: %s", drafts)
	}

	// On a phone: from New task, what was typed is the idea.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.run("to the board", `document.querySelector(".nav > button[data-view=board]").click(); true`)
	b.waitJS("the board", `document.querySelector("#view-board.active") && !document.querySelector("#new-todo").hidden`)
	b.until("open New task", `document.querySelector("#quick-sheet").open`, chromedp.Click(chromedp.ID("new-todo")))
	b.typeInto("type a task", ".quick-row", "Let people export the board as CSV")
	b.until("open Something bigger?", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.ID("quick-bigger")))
	b.clickTextUntil(".pop-menu button", "Write a feature brief", `document.querySelector("#feature-sheet").open && !document.querySelector("#quick-sheet").open`)
	b.waitJS("the text as the idea, for a new card, the compact steps", `document.querySelector("#plan-idea").value === "Let people export the board as CSV" &&
		document.querySelector("#plan-card").textContent.includes("a new card") && document.querySelector("#plan-stepper-compact").textContent === "Step 1 of 4 · Idea" &&
		document.querySelector("#feature-sheet").offsetWidth >= innerWidth - 1`)
	shot(b, "feature-idea-phone")
	b.until("start the interview", interviewShows, startInterview)
	b.waitJS("the question", `document.querySelector(".plan-q-card:not(:disabled)")`)
	shot(b, "feature-interview-phone")
	b.until("close it", `!document.querySelector("#feature-sheet").open`, chromedp.Click(chromedp.CSS(`#feature-sheet .sheet-head .icon-btn`)))
	h.api.must("GET", "/api/plans", nil, http.StatusOK, &drafts)
	if len(drafts) != 1 || !strings.Contains(string(drafts[0]), `"kind":"feature"`) {
		t.Errorf("the phone's draft: %s", drafts)
	}

	// Planning's New card: what was typed is the idea, and no card is
	// added until the guide saves it; its draft is listed as a feature's.
	b.run("to Planning", `document.querySelector(".nav > button[data-view=planning]").click(); true`)
	b.menuPick("#pl-head-more", "New card", `document.querySelector(".pl-composer .pl-compose-text")`, "") // a phone's: under ⋯
	b.do("type a card", chromedp.SendKeys(chromedp.CSS(".pl-compose-text"), "Dark mode"))
	b.until("write a feature brief instead", `document.querySelector("#feature-sheet").open && !document.querySelector(".pl-composer")`,
		chromedp.Click(chromedp.CSS(".pl-compose-brief")))
	b.waitJS("the text as the idea", `document.querySelector("#plan-idea").value === "Dark mode"`)
	b.until("all briefs", `!document.querySelector("#plan-home").hidden`, chromedp.Click(chromedp.ID("plan-all")))
	b.waitJS("the draft, a feature's", `document.querySelector("#plan-drafts .plan-draft-meta")?.textContent.startsWith("Feature · app · Interview")`)
	shot(b, "feature-drafts-phone")
	b.until("close it", `!document.querySelector("#feature-sheet").open`, chromedp.Click(chromedp.CSS(`#feature-sheet .sheet-head .icon-btn`)))
	var cards []json.RawMessage
	h.api.must("GET", "/api/planning/cards", nil, http.StatusOK, &cards)
	if len(cards) != 2 { // Export reports, and the phone's
		t.Errorf("cards: %s", cards)
	}
}

// What the user changed after a failed request isn't lost: Try again in the
// interview sends the answers as they are now, and an edit to the brief that
// couldn't be saved stays in the box, and is saved by the next step.
func TestBrowserFeatureBriefRetry(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	var c struct{ ID string }
	h.api.must("POST", "/api/planning/cards", map[string]any{"title": "Export reports", "description": "Finance wants the reports as files.",
		"column": "ideas", "project": h.project.ID}, http.StatusCreated, &c)

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.until("open Planning", `document.querySelector("#view-planning.active")`,
		chromedp.Click(chromedp.CSS(`.nav > button[data-view=planning]`)))
	card := fmt.Sprintf(`#view-planning .pl-card[data-id=%q]`, c.ID)
	b.until("open the card", `!document.querySelector("#card-detail").hidden && !!document.querySelector("#pd-desc")`,
		chromedp.Click(chromedp.CSS(card+" .pl-open")))
	b.until("write a feature brief", `document.querySelector("#feature-sheet").open && !document.querySelector("#feature-slot #plan-work").hidden`,
		chromedp.Click(chromedp.CSS(`#pd-brief`)))
	b.until("start the interview", interviewShows, startInterview)
	b.waitJS("the question", `document.querySelector(".plan-q-card:not(:disabled) .plan-own")`)

	// While __fail is set, answers and saves of the brief fail; __failed counts them.
	b.run("make requests fail on demand", `(() => {
		const real = window.fetch;
		window.__fail = true;
		window.__failed = 0;
		window.fetch = async function (u, o) {
			const url = String(u?.url || u), brief = o?.method === "PATCH" && String(o.body).includes('"brief"');
			if (window.__fail && url.includes("/api/plans/") && (url.endsWith("/interview") || brief)) {
				window.__failed++;
				return new Response(JSON.stringify({ error: "no luck" }), { status: 502, headers: { "Content-Type": "application/json" } });
			}
			return real.apply(this, arguments);
		};
		return true;
	})()`)
	typeOver := func(sel, text string) string {
		return fmt.Sprintf(`(() => { const e = document.querySelector(%q); e.value = %q; e.dispatchEvent(new Event("input", { bubbles: true })); return true; })()`, sel, text)
	}

	b.run("answer", typeOver(".plan-q-card .plan-own", "The old answer"))
	b.run("send it", `document.querySelector(".plan-compose .btn.primary").click(); true`)
	b.waitJS("the error, and the answer to change", `document.querySelector(".plan-error .btn") && document.querySelector(".plan-q-card:not(:disabled) .plan-own")?.value === "The old answer"`)
	b.run("correct the answer", typeOver(".plan-q-card .plan-own", "The new answer"))
	b.run("try again", `window.__fail = false; document.querySelector(".plan-error .btn").click(); true`)
	b.waitJS("the corrected answer, sent", `document.querySelector("#plan-talk .plan-qa-a")?.textContent === "The new answer" && !document.querySelector(".plan-error")`)

	b.until("review the brief", `!document.querySelector('.plan-pane[data-step="brief"]').hidden`, chromedp.Click(chromedp.CSS(`#plan-next:not(:disabled)`)))
	b.run("edit the brief", `window.__fail = true; window.__failed = 0; true`)
	b.run("type", typeOver("#plan-brief", "# My edit"))
	b.waitJS("the save failed", `window.__failed === 1 && document.querySelector("#plan-saved").textContent === "Not saved"`)
	b.run("preview", `document.activeElement?.blur(); document.querySelector('[data-brief="preview"]').click(); true`)
	b.waitJS("the edit, in the preview", `document.querySelector("#plan-brief-preview h1")?.textContent === "My edit" && document.querySelector("#plan-brief").value === "# My edit"`)
	b.run("next", `document.querySelector("#plan-next").click(); true`)
	b.waitJS("the step tried again, and stays while it can't be saved", `window.__failed === 2 && document.querySelector("#plan-saved").textContent === "Not saved" &&
		!document.querySelector('.plan-pane[data-step="brief"]').hidden`)
	b.run("next, saved now", `window.__fail = false; document.querySelector("#plan-next").click(); true`)
	b.waitJS("how to start", `!document.querySelector('.plan-pane[data-step="start"]').hidden`)
	var drafts []struct{ Brief string }
	h.api.must("GET", "/api/plans", nil, http.StatusOK, &drafts)
	if len(drafts) != 1 || strings.TrimSpace(drafts[0].Brief) != "# My edit" {
		t.Errorf("the saved brief: %+v", drafts)
	}
}

// interviewShows is true once Start the interview has moved on to the
// interview, while Claude still thinks of its first round.
const interviewShows = `!document.querySelector('.plan-pane[data-step="interview"]').hidden`

// startInterview clicks Start the interview, only while the idea shows. The
// first round takes as long as the fake claude does (a fresh .exe Defender
// scans on Windows, say): a plain click that until tried again would wait
// for Next to be enabled again, and then click Review the brief, which hides
// the questions the test goes on to answer.
var startInterview = chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
	idea, err := chromedp.Evaluate[bool](`!document.querySelector('.plan-pane[data-step="idea"]').hidden && !document.querySelector("#plan-next").disabled`)(ctx, t)
	if err != nil || !idea {
		return err
	}
	_, err = chromedp.Click(chromedp.CSS(`#plan-next:not(:disabled)`))(ctx, t)
	return err
})

// shot saves a screenshot to $DASH_TEST_SHOTS, when set, to look at.
func shot(b *browser, name string) {
	dir := os.Getenv("DASH_TEST_SHOTS")
	if dir == "" {
		return
	}
	if buf, err := chromedp.Run(b.ctx, chromedp.CaptureScreenshot()); err == nil {
		_ = os.WriteFile(filepath.Join(dir, name+".png"), buf, 0o644)
	}
}
