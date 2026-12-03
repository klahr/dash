package main

import (
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// Files Claude shows in a project chat: an image (show_image) shows as a
// picture under the reply, a PDF and a Markdown file (show_file) as chips
// under it, each with its tool's label. A click on the PDF opens it in the
// lightbox, in a frame, on a laptop and on a phone. Loaded again, the reply
// shows them the same way.
func TestBrowserChatShowsFiles(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	wide, phone := newBrowser(t, chrome), newBrowser(t, chrome)
	wide.signIn(h)
	phone.signIn(h)
	phone.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	const panel = `#chat-pane .chat-panel[data-chat]:not([hidden])`
	const reply = panel + ` .msg.assistant:has(.msg-shown)`
	shown := `(() => {
		const r = document.querySelector(` + "`" + reply + "`" + `);
		const names = (sel) => [...(r?.querySelectorAll(sel) || [])].map((c) => c.querySelector(".chip-name").textContent).join(",");
		return names(".msg-images .chip") === "chart.png" && !!r.querySelector(".msg-images .chip img") &&
			names(".msg-files .chip") === "report.pdf,notes.md" && !r.querySelector(".msg-files .chip img");
	})()`
	wide.topMenu("pc-open", `!document.querySelector("#chat-pane").hidden`)
	wide.do("ask for files", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), "show files\r"))
	wide.waitJS("the picture and the chips", shown)
	wide.waitJS("show_file's label", `document.querySelector(`+"`"+panel+"`"+`).textContent.includes("Showed a file")`)

	openPDF := func(b *browser, name string) {
		b.t.Helper()
		b.until("open the PDF", `document.querySelector("dialog.lightbox[open] iframe.lb-pdf-frame")?.src.startsWith("blob:")`,
			chromedp.Click(chromedp.CSS(reply+` .msg-files .chip-link[data-name="report.pdf"]`)))
		b.waitJS("the PDF fills the lightbox", `(() => {
			const f = document.querySelector("dialog.lightbox[open] iframe.lb-pdf-frame").getBoundingClientRect();
			return f.width > innerWidth * 0.8 && f.height > innerHeight * 0.5;
		})()`)
		shot(b, "chatfiles-pdf-"+name)
		b.do("close it", chromedp.KeyEvent(kb.Escape))
		b.waitJS("closed", `!document.querySelector("dialog.lightbox[open]")`)
	}
	shot(wide, "chatfiles-reply-wide")
	openPDF(wide, "wide")

	wide.reload()
	wide.topMenu("pc-open", `!document.querySelector("#chat-pane").hidden`)
	wide.waitJS("the files, loaded again", shown)

	phone.until("open the chat", `!document.querySelector("#chat-pane").hidden`, chromedp.Click(chromedp.ID("nav-chat")))
	phone.waitJS("the phone's files", shown)
	shot(phone, "chatfiles-reply-phone")
	openPDF(phone, "phone")
}
