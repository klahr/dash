// The goal log's words: an entry's text as HTML, with the task it names as a
// link that shows the task's title. No DOM here, so Node tests can import it.
import { renderMarkdown } from "./markdown.js";

// TASK_MARK holds the task mention's place while the markdown renders: U+E000,
// a private-use character the renderer passes through unchanged. It is built
// from its code, never typed into a string, because tools that clean text drop
// invisible characters (an empty mark put every link before the <p>). It is
// taken out of the entry's own text first, so the only one in the HTML is ours.
export const TASK_MARK = String.fromCharCode(0xe000);
const escRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// taskLogHTML is text rendered as markdown, with its first mention of task
// todo ("task X" or "task X (\"title\")") replaced by linkFor(name). nameOf
// gets the quoted title (or "") and returns the task's name to show. Text
// that doesn't mention the task is plain markdown.
export function taskLogHTML(text, todo, nameOf, linkFor) {
  text = (text || "").split(TASK_MARK).join("");
  const re = new RegExp(`\\b[Tt]ask #?${escRe(todo)}(?: \\("((?:[^"\\\\]|\\\\.)*)"\\))?`);
  if (!todo || !re.test(text)) return renderMarkdown(text);
  let quoted = "";
  text = text.replace(re, (_, q) => { quoted = (q || "").replace(/\\(.)/g, "$1"); return TASK_MARK; });
  const name = nameOf(quoted);
  // "Queued task X: <its title>": the title is the link already.
  const tail = text.match(/: ([^\n]*)$/);
  if (tail && name && tail[1].replace(/…$/, "") && name.startsWith(tail[1].replace(/…$/, ""))) text = text.slice(0, tail.index);
  const html = renderMarkdown(text);
  const link = linkFor(name);
  // A function: no $& expansion of the title. Should the renderer ever lose
  // the mark, the link goes at the end rather than nowhere.
  return html.includes(TASK_MARK) ? html.replace(TASK_MARK, () => link) : html + link;
}
