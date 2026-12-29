// People at work: they look at lists, search, raise requests and approve them, and pause one
// to three seconds between two steps. PEOPLE sets how many work at the same time.
import { SharedArray } from 'k6/data';
import { sleep } from 'k6';
import { browse, decide, options as shared, report, request } from './steps.js';

const users = new SharedArray('users', () => JSON.parse(open('/load/users.json')));
const people = Number(__ENV.PEOPLE);

export const options = {
  ...shared,
  scenarios: {
    office: {
      executor: 'ramping-vus', startVUs: 0, gracefulStop: '15s', gracefulRampDown: '10s',
      stages: [{ duration: '10s', target: people }, { duration: __ENV.DURATION || '50s', target: people }],
    },
  },
};

export default function () {
  const user = users[(__VU * 7) % users.length]; // spreads the roles and companies
  const chance = Math.random();
  if (user.role === 'requester' && chance < 0.25) request(user, user.category, 1000);
  else if (user.role !== 'requester' && user.role !== 'admin' && chance < 0.35) decide(user);
  else browse(user);
  sleep(1 + Math.random() * 2);
}

export const handleSummary = report;
