// Tests for webURL (web/static/weburl.js): only an http(s) link becomes an
// href. Run with `node --test web/`; groups_test.go runs them as part of
// `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { webURL } from "./static/weburl.js";

test("http and https links are kept as they are", () => {
  assert.equal(webURL("https://a.example/x"), "https://a.example/x");
  assert.equal(webURL("http://a.example"), "http://a.example");
  assert.equal(webURL("HTTPS://a.example/run?id=1#log"), "HTTPS://a.example/run?id=1#log");
});

test("any other link, or none, is empty", () => {
  for (const u of ["javascript:alert(1)", " javascript:alert(1)", "JavaScript:alert(1)", "data:text/html,x",
    "vbscript:x", "file:///etc/passwd", "ftp://a.example", "/relative/path", "a.example", "", undefined, null]) {
    assert.equal(webURL(u), "", String(u));
  }
});
