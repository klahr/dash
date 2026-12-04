package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// A runner reports its hardware when it connects, and its page shows it.
// A task that prefers a label no runner has waits queued: its card says what
// for and since when, with Start now, which runs it on the runner there is;
// the task form has the Prefers field. On a wide screen and a phone.
func TestBrowserPrefersRunners(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.signIn(h)
	shot := func(name string) {
		if dir := os.Getenv("DASH_TEST_SHOTS"); dir != "" {
			buf, err := chromedp.Run(b.ctx, chromedp.FullScreenshot(90))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name+".jpg"), buf, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	// The hub has the runner's hardware, and its labels.
	var list struct {
		Runners []struct {
			Hardware *struct {
				Cores int `json:"cores"`
			} `json:"hardware"`
			DefaultLabels []string `json:"default_labels"`
		} `json:"runners"`
	}
	waitFor(t, nil, "the runner's hardware", func() bool {
		api.must("GET", "/api/runners", nil, http.StatusOK, &list)
		return len(list.Runners) == 1 && list.Runners[0].Hardware != nil && list.Runners[0].Hardware.Cores > 0
	})
	b.openStatus(`!!document.querySelector("#status-list .status-runner:not(.status-runner-more)")`)
	b.until("open the runner's page", `/\d+ cores?/.test(document.querySelector("#runner-detail .runner-hardware")?.textContent || "")`,
		chromedp.Click(chromedp.CSS(`#status-list .status-runner:not(.status-runner-more)`)))
	shot("prefers-runner-wide")
	b.until("close the Runners sheet", `!document.querySelector("#runners-sheet").open`, chromedp.KeyEvent(kb.Escape))

	for _, size := range []struct {
		name  string
		vp    chromedp.Action[chromedp.Void]
		phone bool
	}{
		{"wide", chromedp.EmulateViewport(1280, 900), false},
		{"phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch), true},
	} {
		b.do("a "+size.name+" screen", size.vp)
		var td struct{ ID string }
		api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Train " + size.name, "prompt": "train it", "prefers": []string{"big-gpu"}, "enqueue": true}, http.StatusCreated, &td)
		waitFor(t, nil, "the task to wait for a preferred runner", func() bool {
			var x struct{ Status, Waiting string }
			api.must("GET", "/api/todos/"+td.ID, nil, http.StatusOK, &x)
			if x.Status != "queued" {
				t.Fatalf("the task is %s, want it queued, waiting for big-gpu", x.Status)
			}
			return strings.HasPrefix(x.Waiting, "waiting for a preferred runner with big-gpu")
		})
		if size.phone {
			b.until("show the queued lane", `document.querySelector("#board .col.active")?.dataset.lane === "queued" || !document.querySelector(".lane-tab")?.offsetParent`,
				chromedp.Click(chromedp.CSS(`.lane-tab[data-lane="queued"]`)))
		}
		b.waitCard(td.ID, "queued")
		card := cardSel(td.ID)
		b.waitJS("the wait, since when, and Start now", fmt.Sprintf(`(() => {
			const c = document.querySelector(%q);
			const chip = c.querySelector(".start-now-chip");
			return /^Waiting for big-gpu since /.test(c.querySelector(".todo-sub")?.textContent || "") &&
				/Prefers big-gpu/.test(c.querySelector(".prefer-chip")?.textContent || "") &&
				!!chip && chip.getBoundingClientRect().right <= innerWidth;
		})()`, card))
		shot("prefers-card-" + size.name)

		b.openTask(td.ID)
		b.waitJS("the task says so, with Start now", `(() => {
			const btns = [...document.querySelectorAll("#d-actions button")].map((e) => e.textContent.trim());
			return btns.includes("Start now") && /runs on any runner after 15 min/.test(document.querySelector("#d-error").textContent) &&
				/Prefers big-gpu/.test(document.querySelector("#d-meta").textContent);
		})()`)
		b.waitJS("no sideways scrolling", `document.documentElement.scrollWidth <= innerWidth + 1`)
		shot("prefers-task-" + size.name)
		b.clickTextUntil("#d-actions button", "Start now", `!document.querySelector("#d-actions button.primary")?.textContent.includes("Start now")`)
		waitFor(t, nil, "the task to run on the runner there is", func() bool {
			var x struct{ Status string }
			api.must("GET", "/api/todos/"+td.ID, nil, http.StatusOK, &x)
			return x.Status != "queued"
		})
		b.until("close the task", `document.querySelector("#detail").hidden`, chromedp.KeyEvent(kb.Escape))
	}

	// The project's wait, in Project settings → Agent & runners, saves itself.
	b.do("a wide screen", chromedp.EmulateViewport(1280, 900))
	b.until("open the project menu", `document.querySelector("#project-menu").open`, chromedp.Click(chromedp.CSS(`#project-menu > summary`)))
	b.until("open the settings", `document.querySelector("#settings-sheet").open`, chromedp.Click(chromedp.ID("pm-settings")))
	b.until("show Agent & runners", `document.querySelector('#settings-sheet .rail-section[data-section="claude"]').classList.contains("current")`,
		chromedp.Click(chromedp.CSS(`#settings-sheet .rail-item[data-rail="claude"]`)))
	b.waitJS("the wait field", `!!document.querySelector("#settings-form [name=prefer_wait]")?.offsetParent`)
	b.do("set 30 minutes", chromedp.SetValue(`#settings-form [name=prefer_wait]`, ""), chromedp.SendKeys(`#settings-form [name=prefer_wait]`, "30"+kb.Tab))
	shot("prefers-settings-wide")
	waitFor(t, nil, "the project to wait 30 minutes", func() bool {
		var p struct {
			PreferWait int `json:"prefer_wait"`
		}
		api.must("GET", "/api/projects/"+pid, nil, http.StatusOK, &p)
		return p.PreferWait == 30
	})
	// The browser too: the task form reads the project's wait when it opens,
	// and the hub may have it before the browser has the PATCH's answer.
	b.waitJS("saved", `document.querySelector("#settings-sheet .save-note")?.textContent === "Saved"`)
	b.until("close the settings", `!document.querySelector("#settings-sheet").open`, chromedp.KeyEvent(kb.Escape))

	// The task form: Prefers runners with, under Advanced, on a phone.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.until("open the full task form", `document.querySelector("#todo-sheet").open`, chromedp.KeyEvent("N"))
	b.waitJS("the Prefers field", `!document.querySelector("#todo-prefer-field").hidden && document.querySelector("#todo-form").prefer_wait.placeholder === "30"`)
	b.until("open Advanced", `document.querySelector("#todo-advanced").open`, chromedp.Click(chromedp.CSS(`#todo-advanced > summary`)))
	b.waitJS("it fits", `(() => { const r = document.querySelector("#todo-form").prefers.getBoundingClientRect(); return r.width > 100 && r.right <= innerWidth; })()`)
	shot("prefers-form-phone")
}
