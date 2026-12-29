import http from 'k6/http';
import { check } from 'k6';
import { Counter } from 'k6/metrics';

const base = 'http://api:8080/api/v1';
const words = ['Cable', 'Pump', 'basement', 'Generator', 'unit 12', 'PR-2020-0019', 'nothing like this'];
const submitted = new Counter('requests_submitted');
const refused = new Counter('requests_refused_budget');

// The targets of the specification. "search" is part of reading but shown on its own.
export const options = {
  summaryTrendStats: ['med', 'p(95)', 'p(99)', 'max'],
  thresholds: {
    'http_req_duration{kind:read}': ['p(95)<200'],
    'http_req_duration{kind:search}': ['p(95)<200'],
    'http_req_duration{kind:write}': ['p(95)<500'],
    checks: ['rate>0.999'],
  },
};

function params(user, kind, name) {
  return {
    headers: {
      Authorization: `Bearer ${user.token}`, 'X-Organization-Id': user.organization, 'Content-Type': 'application/json',
      'Idempotency-Key': `${__VU}-${__ITER}-${Math.random().toString(36).slice(2)}`,
    },
    tags: { kind, name },
  };
}

function get(user, path, name, kind = 'read') {
  const r = http.get(base + path, params(user, kind, name));
  check(r, { [`${name} answers`]: (x) => x.status === 200 });
  return r;
}

const post = (user, path, body, name) => http.post(base + path, JSON.stringify(body), params(user, 'write', name));

export function browse(user) {
  const chance = Math.random();
  if (chance < 0.35) {
    if (user.role === 'admin') { get(user, '/members', 'members'); return; }
    const rows = get(user, '/requisitions?limit=25', 'request list').json('data');
    if (rows && rows.length) get(user, `/requisitions/${rows[Math.floor(Math.random() * rows.length)].id}`, 'request');
  } else if (chance < 0.5) {
    if (user.role === 'admin') { get(user, '/audit-logs?limit=25', 'audit log'); return; }
    get(user, `/requisitions?limit=25&q=${encodeURIComponent(words[Math.floor(Math.random() * words.length)])}`, 'search', 'search');
  } else if (chance < 0.75) {
    get(user, '/dashboard/summary', 'dashboard');
  } else {
    get(user, '/notifications?limit=25', 'notifications');
  }
}

export function request(user, category, price) {
  const created = post(user, '/requisitions', {
    project_id: user.project, cost_category_id: category, required_date: '2027-12-01', justification: 'Cable for the load test',
    lines: [{ description: 'Cable', unit: 'm', quantity: '1', unit_price_minor: price, tax_rate_bps: 0 }],
  }, 'create request');
  if (!check(created, { 'request created': (r) => r.status === 201 })) return;
  const sent = post(user, `/requisitions/${created.json('data.id')}/submit`, { version: 1 }, 'submit request');
  const over = sent.status !== 200 && String(sent.body).includes('budget_exceeded');
  check(sent, { 'request submitted, or refused for budget': (r) => r.status === 200 || over });
  if (sent.status === 200) submitted.add(1);
  if (over) refused.add(1);
}

export function decide(user) {
  const tasks = get(user, '/approval-tasks?limit=25', 'approval inbox').json('data');
  if (!tasks || !tasks.length) return;
  const task = tasks[Math.floor(Math.random() * tasks.length)];
  const r = post(user, `/approval-tasks/${task.id}/approve`, { reason: 'fine' }, 'approve');
  check(r, { 'approved, or a colleague was faster': (x) => x.status === 200 || x.status === 409 });
}

const ms = (n) => (n === undefined ? '-' : `${n.toFixed(n < 10 ? 1 : 0)} ms`);

export function report(data) {
  const m = data.metrics;
  const lines = ['| | median | 95% within | 99% within | slowest |', '|---|---|---|---|---|'];
  for (const [label, kind] of [['Reading', 'read'], ['Searching', 'search'], ['Writing', 'write']]) {
    const t = m[`http_req_duration{kind:${kind}}`];
    if (t && t.values.max > 0) lines.push(`| ${label} | ${ms(t.values.med)} | ${ms(t.values['p(95)'])} | ${ms(t.values['p(99)'])} | ${ms(t.values.max)} |`);
  }
  const count = (name) => (m[name] ? m[name].values.count : 0);
  lines.push('', `${m.http_reqs.values.count} requests, ${m.http_reqs.values.rate.toFixed(0)} per second; ` +
    `${m.checks.values.fails} of ${m.checks.values.passes + m.checks.values.fails} answers wrong; ` +
    `${count('requests_submitted')} requests submitted, ${count('requests_refused_budget')} refused for lack of budget`);
  const failed = [];
  const walk = (g) => { g.checks.forEach((c) => { if (c.fails) failed.push(`WRONG: ${c.name}: ${c.fails}`); }); g.groups.forEach(walk); };
  walk(data.root_group);
  return { stdout: `${lines.concat(failed).join('\n')}\n` };
}
