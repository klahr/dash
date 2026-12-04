# Three.js r187

`three.module.js` and `three.core.js` (which it imports) are the ES module build of
[Three.js](https://threejs.org) 0.187.0, copied unchanged from the npm package's `build/`
folder. `LICENSE` is its MIT license. The wall's Dive view (`wallviews/dive*.js`) uses it.

To update, copy the same two files and `LICENSE` from a newer `three` package
(`npm pack three@<version>`), and change the version here.
