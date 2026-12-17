import http from 'k6/http';
import { check, sleep } from 'k6';
import { Rate } from 'k6/metrics';
import { uuidv4 } from 'https://jslib.k6.io/k6-utils/1.4.0/index.js';
import crypto from 'k6/crypto';
import encoding from 'k6/encoding';

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const JWT_SECRET = __ENV.JWT_SECRET || 'change-me';
const HumanSuccess = new Rate('human_success');
const BotSuccess = new Rate('bot_success');

export const options = {
  scenarios: {
    humans: { executor: 'constant-vus', exec: 'human', vus: Math.max(1, Math.floor(Number(__ENV.VUS || 20) / 2)), duration: __ENV.DURATION || '15s' },
    bots: { executor: 'constant-vus', exec: 'bot', vus: Math.max(1, Math.floor(Number(__ENV.VUS || 20) / 2)), duration: __ENV.DURATION || '15s' },
  },
};

export function setup() {
  const admin = token('admin', 'admin');
  const sale = http.post(`${BASE_URL}/api/sales`, JSON.stringify({
    name: `fairness-${Date.now()}`, price_cents: 1, total_stock: 100,
    start_time: new Date(Date.now() + 10000).toISOString(),
    end_time: new Date(Date.now() + 3600000).toISOString(),
  }), { headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${admin}` } });
  check(sale, { 'fairness sale created': (r) => r.status === 201 });
  const saleID = JSON.parse(sale.body).id;
  const status = http.patch(`${BASE_URL}/api/sales/${saleID}/status`, JSON.stringify({ status: 'active' }), { headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${admin}` } });
  check(status, { 'fairness sale activated': (r) => r.status === 204 });
  return { saleID };
}

export function human(data) {
  runCohort(data, true);
}

export function bot(data) {
  runCohort(data, false);
}

function runCohort(data, human) {
  const user = `${human ? 'human' : 'bot'}-${__VU}`;
  const auth = { Authorization: `Bearer ${token(user, 'user')}` };
  if (__ITER === 0) {
    if (!human) sleep(2);
    http.post(`${BASE_URL}/api/sales/${data.saleID}/waitlist`, null, { headers: auth });
    sleep(12);
  }
  let waiting = null;
  for (let attempt = 0; attempt < 20; attempt++) {
    const position = http.get(`${BASE_URL}/api/sales/${data.saleID}/waitlist/position`, { headers: auth });
    if (position.status === 200) {
      waiting = JSON.parse(position.body);
      if (waiting.admission_token) break;
    }
    sleep(1);
  }
  if (!waiting || !waiting.admission_token) {
    if (human) {
      const response = http.post(`${BASE_URL}/api/sales/${data.saleID}/reservations`, null, { headers: { Authorization: auth.Authorization, 'Idempotency-Key': uuidv4() } });
      HumanSuccess.add(response.status === 201 ? 1 : 0);
      check(response, { 'human fallback response is bounded': (r) => r.status === 201 || r.status === 403 || r.status === 409 || r.status === 429 });
    }
    return;
  }
  const headers = { Authorization: auth.Authorization, 'Idempotency-Key': uuidv4() };
  if (human && waiting.admission_token) {
    headers['X-Admission-Token'] = waiting.admission_token;
    headers['X-Admission-Proof'] = solve(waiting.admission_challenge, waiting.proof_difficulty);
  }
  const response = http.post(`${BASE_URL}/api/sales/${data.saleID}/reservations`, null, { headers });
  const success = response.status === 201;
  (human ? HumanSuccess : BotSuccess).add(success ? 1 : 0);
  check(response, { 'human or bot response is bounded': (r) => r.status === 201 || r.status === 403 || r.status === 409 || r.status === 429 });
}

function solve(challenge, difficulty) {
  for (let nonce = 0; ; nonce++) {
    const proof = String(nonce);
    const digest = crypto.sha256(`${challenge}:${proof}`, 'hex');
    let bits = 0;
    for (const char of digest) {
      const value = parseInt(char, 16);
      if (value === 0) { bits += 4; continue; }
      if (value < 8) bits += 1;
      if (value < 4) bits += 1;
      if (value < 2) bits += 1;
      break;
    }
    if (bits >= difficulty) return proof;
  }
}

function token(subject, role) {
  const header = encoding.b64encode(JSON.stringify({ alg: 'HS256', typ: 'JWT' }), 'rawurl');
  const payload = encoding.b64encode(JSON.stringify({ sub: subject, role, exp: Math.floor(Date.now() / 1000) + 86400 }), 'rawurl');
  const unsigned = `${header}.${payload}`;
  return `${unsigned}.${crypto.hmac('sha256', JWT_SECRET, unsigned, 'base64rawurl')}`;
}
