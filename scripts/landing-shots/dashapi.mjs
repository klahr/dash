// A small Dash API client, shared by seed.mjs, seed-game.mjs and preview.mjs.
import { sleep } from './cdp.mjs';

// client returns helpers that call the Dash at base and keep its session
// cookie. user is the username login uses when DASH_USERNAME isn't set, and
// secs how long until waits by default.
export function client(base, { user = 'demo', secs = 90 } = {}) {
  let cookie = '';

  // api sends a JSON request and returns the parsed JSON reply.
  async function api(method, path, body) {
    const res = await fetch(base + path, {
      method, headers: { 'Content-Type': 'application/json', Cookie: cookie },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const set = res.headers.get('set-cookie');
    if (set) cookie = set.split(';')[0];
    const text = await res.text();
    if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`);
    return text ? JSON.parse(text) : null;
  }

  // login signs in as $DASH_USERNAME (or user) with $DASH_PASSWORD.
  const login = () => api('POST', '/api/login', {
    username: process.env.DASH_USERNAME || user,
    password: process.env.DASH_PASSWORD || 'demo-password-for-shots',
  });

  // until polls fn every half second until it returns something truthy,
  // and returns that, or throws after s seconds.
  async function until(what, fn, s = secs) {
    for (let i = 0; i < s * 2; i++) {
      const v = await fn();
      if (v) return v;
      await sleep(500);
    }
    throw new Error(`timed out waiting for ${what}`);
  }

  const todo = (id) => api('GET', `/api/todos/${id}`);
  // status waits until task id is in one of the statuses in want.
  const status = (id, ...want) => until(`${id} to be ${want.join(' or ')}`, async () => want.includes((await todo(id)).status));

  return { api, login, until, todo, status };
}
