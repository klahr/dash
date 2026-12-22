# xterm.js

`xterm.js` and `xterm.css` are [xterm.js](https://xtermjs.org) (`@xterm/xterm`), and
`addon-fit.js` is its fit addon (`@xterm/addon-fit`), as published on npm. The first line of
each file has its version. `LICENSE` and `LICENSE-addon-fit` are their MIT licenses. The
terminals (`app/terminal.js`) use them.

The versions come from [`web/editor-bundle`](../../../editor-bundle)'s lock file, which CI
audits. To update, run there:

```sh
npm install --save-dev @xterm/xterm@<version> @xterm/addon-fit@<version>
npm run build:xterm
```

Then try a terminal: typing, resizing, and scrolling with a wheel and on a phone.
