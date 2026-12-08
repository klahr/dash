# Three.js r187

`three.min.js` is [Three.js](https://threejs.org) 0.187.0 as one minified ES module: the npm
package's `build/three.module.js` and the `three.core.js` it imports, bundled with esbuild.
`LICENSE` is its MIT license. The wall's Dive view (`wallviews/dive*.js`) uses it.

To update, unpack a newer `three` package and bundle it again from that folder:

```sh
npm pack three@<version>
tar xzf three-<version>.tgz
npx esbuild@0.28.2 package/build/three.module.js --bundle --format=esm --minify --legal-comments=inline --outfile=three.min.js
```

Copy `three.min.js` and `package/LICENSE` here, and change the version in this file.
