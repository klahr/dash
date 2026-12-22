# Editor bundle

Builds `web/static/vendor/codemirror.js`, the CodeMirror 6 module the prompt
editor (`web/static/editor.js`) imports, and copies xterm.js and its fit addon to
`web/static/vendor/xterm`, for the terminals (`web/static/app/terminal.js`). The
output is committed, so `go build` needs no Node. Rebuild after changing
`entry.js` or the dependencies:

    npm ci
    npm audit
    npm run build

`npm run build:codemirror` and `npm run build:xterm` do one of them.

The output ships in the app, so fix what `npm audit` reports before you commit
it. CI also runs `npm audit --audit-level=high` here and in `scripts/tutorials`.
