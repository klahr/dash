#!/usr/bin/env node
// Starts the live preview of a demo task in review on the runner that ran
// it, and prints its address. The hub's task pane doesn't offer Preview for
// a task on a runner yet, but the hub serves the runner's preview at
// <task>-<runner>.<preview domain> (see README.md here).
//
//   node scripts/landing-shots/preview.mjs "Validate the webhook URL"
import { client } from './dashapi.mjs';

const [title] = process.argv.slice(2);
if (!title) throw new Error('usage: preview.mjs "<task title>"');
const { api, login } = client(process.env.DEMO_HUB || 'http://127.0.0.1:7791', { user: 'demo' });

await login();
const runners = (await api('GET', '/api/runners')).runners;
let task;
for (const p of await api('GET', '/api/projects')) {
  task = (await api('GET', `/api/projects/${p.id}/todos`)).find((t) => t.title === title && t.status === 'review');
  if (task) break;
}
if (!task) throw new Error(`no task "${title}" in review`);
const runner = runners.find((r) => r.id === task.runner);
if (!runner) throw new Error(`"${title}" didn't run on a runner`);
const pv = await api('POST', `/peer/${encodeURIComponent(runner.name)}/api/todos/${task.remote_id}/preview`, {});
console.log(pv.url);
