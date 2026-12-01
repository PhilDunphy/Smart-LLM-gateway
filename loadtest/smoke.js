// k6 load test: mixed easy/hard traffic from two teams.
// Run: make load   (or: k6 run loadtest/smoke.js)
import http from 'k6/http';
import { check } from 'k6';

export const options = {
  scenarios: {
    alpha: { executor: 'constant-arrival-rate', rate: 40, timeUnit: '1s', duration: __ENV.DURATION || '1m', preAllocatedVUs: 50, env: { KEY: 'sk-alpha-demo' } },
    beta:  { executor: 'constant-arrival-rate', rate: 2,  timeUnit: '1s', duration: __ENV.DURATION || '1m', preAllocatedVUs: 5,  env: { KEY: 'sk-beta-demo' } },
  },
  thresholds: {
    'http_req_duration{expected_response:true}': ['p(95)<1500'],
    'checks': ['rate>0.95'],
  },
};

const easy = ['What is 2+2?', 'Capital of Japan?', 'Translate hello to Hindi', 'Define DNS'];
const hard = [
  'Explain step by step how to design a rate limiter for a distributed system and compare the trade-offs',
  'Debug and refactor this code:\n```python\ndef f(x):\n  return f(x-1)\n```',
];

export default function () {
  const isHard = Math.random() < 0.3;
  const pool = isHard ? hard : easy;
  const q = pool[Math.floor(Math.random() * pool.length)] + (Math.random() < 0.5 ? '' : ` #${__ITER}`);
  const res = http.post('http://localhost:8080/v1/chat/completions',
    JSON.stringify({ model: 'auto', messages: [{ role: 'user', content: q }] }),
    { headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${__ENV.KEY}` } });
  check(res, { 'served or fairly limited': (r) => r.status === 200 || r.status === 429 });
}
