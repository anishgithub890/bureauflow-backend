// Fifty people of one company submit requests to one budget as fast as they can. It has room
// for exactly 1,000 of them; the rest must be refused.
import { SharedArray } from 'k6/data';
import { options as shared, report, request } from './steps.js';

const users = new SharedArray('rivals', () => JSON.parse(open('/load/users.json')).filter((u) => u.contested && u.role === 'requester'));

export const options = {
  ...shared,
  thresholds: { ...shared.thresholds, 'http_req_duration{kind:write}': ['max<30000'] }, // the everyday target does not apply here
  scenarios: { contest: { executor: 'per-vu-iterations', vus: 50, iterations: 24, maxDuration: '90s' } },
};

export default function () {
  request(users[(__VU - 1) % users.length], users[0].contested, 1000);
}

export const handleSummary = report;
