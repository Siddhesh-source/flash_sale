import http from 'k6/http';
import { check } from 'k6';
import { sleep } from 'k6';
import { Trend } from 'k6/metrics';
import { uuidv4 } from 'https://jslib.k6.io/k6-utils/1.4.0/index.js';
import crypto from 'k6/crypto';
import encoding from 'k6/encoding';

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const RATE = Number(__ENV.RATE || 50000);
const DURATION = __ENV.DURATION || '10s';
const JWT_SECRET = __ENV.JWT_SECRET || 'change-me';
const MODE = __ENV.MODE || 'stampede';
const AdmittedReserveLatency = new Trend('admitted_reserve_latency');
const ShedReserveLatency = new Trend('shed_reserve_latency');

export const options = {
  scenarios: {
    stampede: {
      executor: 'constant-arrival-rate',
      rate: RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: Number(__ENV.PREALLOCATED_VUS || 1000),
      maxVUs: Number(__ENV.MAX_VUS || 50000),
    },
  },
  thresholds: {
    'http_req_duration{name:reserve}': ['p(95)<500', 'p(99)<1000'],
  },
  summaryTrendStats: ['avg', 'min', 'med', 'max', 'p(90)', 'p(95)', 'p(99)', 'p(99.9)', 'count'],
};

export function setup() {
  const adminToken = token('admin', 'admin');
  const sale = http.post(`${BASE_URL}/api/sales`, JSON.stringify({
    name: `stampede-${Date.now()}`,
    price_cents: 1,
    total_stock: 1000,
    start_time: new Date(Date.now() - 60000).toISOString(),
    end_time: new Date(Date.now() + 3600000).toISOString(),
  }), { headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${adminToken}` } });
  check(sale, { 'sale created': (r) => r.status === 201 });
  const saleID = JSON.parse(sale.body).id;
  const status = http.patch(`${BASE_URL}/api/sales/${saleID}/status`, JSON.stringify({ status: 'active' }), { headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${adminToken}` } });
  check(status, { 'sale activated': (r) => r.status === 204 });
  return { saleID, adminToken };
}

export default function (data) {
  const user = `load-${__VU}-${__ITER}-${uuidv4()}`;
  const userToken = token(user, 'user');
  if (MODE === 'mixed' && __ITER % 5 === 0) {
    const response = http.get(`${BASE_URL}/api/sales/${data.saleID}`, {
      headers: { Authorization: `Bearer ${userToken}` },
      tags: { name: 'read-sale' },
    });
    check(response, { 'sale read succeeds': (r) => r.status === 200 || r.status === 429 });
    return;
  }
  const response = http.post(`${BASE_URL}/api/sales/${data.saleID}/reservations`, null, {
    headers: { Authorization: `Bearer ${userToken}`, 'Idempotency-Key': uuidv4() },
    tags: { name: 'reserve' },
  });
  check(response, {
    'reserve admitted, sold out or shed': (r) => r.status === 201 || r.status === 409 || r.status === 503,
    'no unexpected server error': (r) => r.status < 500 || r.status === 503,
  });
  if (response.status === 201 || response.status === 409) {
    AdmittedReserveLatency.add(response.timings.duration);
  }
  if (response.status === 503) {
    ShedReserveLatency.add(response.timings.duration);
  }
}

function token(subject, role) {
  const header = encoding.b64encode(JSON.stringify({ alg: 'HS256', typ: 'JWT' }), 'rawurl');
  const payload = encoding.b64encode(JSON.stringify({ sub: subject, role, exp: Math.floor(Date.now() / 1000) + 86400 }), 'rawurl');
  const unsigned = `${header}.${payload}`;
  return `${unsigned}.${crypto.hmac('sha256', JWT_SECRET, unsigned, 'base64rawurl')}`;
}

export function teardown(data) {
  sleep(5);
  const probeToken = token(`probe-${uuidv4()}`, 'user');
  const response = http.get(`${BASE_URL}/api/sales/${data.saleID}`, { headers: { Authorization: `Bearer ${probeToken}` } });
  check(response, { 'final sale readable': (r) => r.status === 200 });
  if (response.status === 200) {
    const stats = JSON.parse(response.body).stats;
    check({ stats }, { 'no oversold stock': ({ stats }) => stats.available >= 0 && stats.reserved >= 0 && stats.available + stats.reserved <= stats.total });
  }
}

export function handleSummary(data) {
  return {
    stdout: textSummary(data),
  };
}

function textSummary(data) {
  const duration = data.metrics.http_req_duration || {};
  const requests = data.metrics.http_reqs || {};
  const values = duration.values || {};
  const requestValues = requests.values || {};
  const admitted = data.metrics.admitted_reserve_latency || {};
  const admittedValues = admitted.values || {};
  return `stampede requests=${requestValues.count || 0} p50=${values.med || 0}ms p95=${values['p(95)'] || 0}ms p99=${values['p(99)'] || 0}ms admitted_p99=${admittedValues['p(99)'] || 0}ms\n`;
}
