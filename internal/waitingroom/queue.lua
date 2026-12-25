-- One hash per run says how many tickets were given out and how far each lane
-- has moved. Nothing is kept per waiting person: only a count per address, and
-- a turn for those who took theirs.
--
-- All runs share one budget of people per second, and each run with people
-- waiting gets an equal part. KEYS[2] holds those runs and when each was last
-- looked at. The share clock in KEYS[3] says how many people any one of them
-- could have let in since it started: with n runs it moves at budget / n. A run
-- remembers the clock at its last look and moves by the difference, so shares
-- stay exact while runs come and go. A run that nobody has looked at for 40
-- seconds, longer than any waiting page takes, gives its part back.
--
-- A line never moves past the last ticket, and a run joins the clock only once
-- somebody waits, so a quiet spell cannot save up turns for a later burst. The
-- front lane goes first, and each lane gets only what those before it leave. When most people have gone
-- home and few turns are taken, the line doubles its speed every ten seconds,
-- or those still waiting would sit behind empty places. Lines move whenever
-- anyone calls this script, so there is no worker to crash.
--
-- Runs share keys, so this needs one Redis primary, not a cluster.
local meta, busy, shared = KEYS[1], KEYS[2], KEYS[3]
local action, budget = ARGV[1], tonumber(ARGV[2])

local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)

if action == 'join' and redis.call('EXISTS', meta) == 0 then
  redis.call('HSET', meta, 'opens_at', ARGV[3], 'epoch', ARGV[4], 'gone_at', ARGV[5])
  redis.call('PEXPIREAT', meta, ARGV[5])
end
local fields = redis.call('HMGET', meta, 'opens_at', 'epoch', 'clock', 'line0', 'line1', 'line2',
  'drawn0', 'drawn1', 'drawn2', 'late0', 'late1', 'late2', 'boost', 'step_at', 'taken')
local opens = tonumber(fields[1] or '')
if not opens then
  return {0}
end
local epoch = tonumber(fields[2])
local boost, stepped = tonumber(fields[13] or '1'), fields[14]
local line, drawn, late = {}, {}, {}
for i = 1, 3 do
  line[i], drawn[i], late[i] = tonumber(fields[3 + i] or '0'), tonumber(fields[6 + i] or '0'), tonumber(fields[9 + i] or '0')
end
local function waiting()
  for i = 1, 3 do
    if now >= opens and line[i] < drawn[i] + late[i] then
      return true
    end
  end
  return false
end

-- Move the share clock.
local before = redis.call('HMGET', shared, 'clock', 'at')
local clock = tonumber(before[1] or '0')
  + math.max(0, now - tonumber(before[2] or now)) / 1000 * budget / math.max(1, redis.call('ZCARD', busy))
redis.call('HSET', shared, 'clock', string.format('%.6f', clock), 'at', string.format('%d', now))
redis.call('PEXPIRE', shared, 120000)
redis.call('ZREMRANGEBYSCORE', busy, '-inf', now - 40000)

-- Move the lines, if this run was sharing the clock or has opened since the
-- last look.
local sharing, due = redis.call('ZSCORE', busy, meta), 0
if sharing then
  due = math.max(0, clock - tonumber(fields[3] or clock)) * boost
elseif waiting() and not stepped then
  due = math.min(now - opens, 40000) / 1000 * budget / (redis.call('ZCARD', busy) + 1)
end
if due > 0 then
  for i = 1, 3 do
    local moved = math.max(0, math.min(drawn[i] + late[i] - line[i], due))
    line[i], due = line[i] + moved, due - moved
  end
  redis.call('HSET', meta, 'line0', string.format('%.6f', line[1]), 'line1', string.format('%.6f', line[2]), 'line2', string.format('%.6f', line[3]))
end

local lane, nth = 0, 0
if action == 'join' then
  -- A guest starts one lane back, and so does each ticket of an address beyond
  -- the first ARGV[6]. KEYS[4] counts those, apart for guests and accounts, or
  -- guests could use up the places of everyone on their network.
  local count = redis.call('INCR', KEYS[4])
  if count == 1 then
    redis.call('PEXPIREAT', KEYS[4], ARGV[5])
  end
  lane = tonumber(ARGV[7]) + (count > tonumber(ARGV[6]) and 1 or 0)
  if now < opens then
    drawn[lane + 1] = redis.call('HINCRBY', meta, 'drawn' .. lane, 1)
  else
    nth = redis.call('HINCRBY', meta, 'late' .. lane, 1)
    late[lane + 1] = nth
  end
end

redis.call('HSET', meta, 'clock', string.format('%.6f', clock))
local step_at, taken = tonumber(stepped or now), tonumber(fields[15] or '0')
if waiting() then
  if not sharing then -- people begin to wait now, so few turns were taken for a good reason
    step_at, taken, boost = now, 0, 1
    redis.call('HSET', meta, 'step_at', string.format('%d', now), 'taken', 0, 'boost', 1)
  end
  redis.call('ZADD', busy, now, meta)
  redis.call('PEXPIRE', busy, 60000)
else
  redis.call('ZREM', busy, meta)
end
if action == 'join' then
  return {epoch, lane, nth}
end

local rate = budget / math.max(1, redis.call('ZCARD', busy))
if now >= opens then
  local step = now - step_at
  if step >= 10000 then
    local used = taken / (rate * step / 1000)
    if used < 0.5 then
      boost = math.min(boost * 2, 1000)
    elseif used > 1 then
      boost = math.max(boost / 2, 1)
    end
    if not waiting() then
      boost = 1
    end
    redis.call('HSET', meta, 'boost', string.format('%.6f', boost), 'step_at', string.format('%d', now), 'taken', 0)
  end
end

if action == 'turn' then
  -- KEYS[4] is this user's turn, ARGV[3] names the ticket, ARGV[4] is how long
  -- a turn lasts. The value is the ticket, a space, and when the turn ends.
  local turn = redis.call('GET', KEYS[4])
  if turn then
    local ticket, ends = string.match(turn, '^(%S+) (%d+)$')
    if tonumber(ends) > now or ticket == ARGV[3] then
      return {epoch, tonumber(ends), now}
    end
  end
  -- People whose place has passed may come back all at once. This keeps them
  -- to one and a half times the rate, after a short burst: on this run, and on
  -- all runs together.
  local function left(key, rate)
    local most = math.max(1, 2 * rate)
    local bucket = redis.call('HMGET', key, 'turns', 'turns_at')
    return math.min(most, tonumber(bucket[1] or most) + (now - tonumber(bucket[2] or now)) * 1.5 * rate / 1000)
  end
  local here, everywhere = left(meta, rate), left(shared, budget)
  if here < 1 or everywhere < 1 then
    return {epoch, 0, now}
  end
  redis.call('HINCRBY', meta, 'taken', 1)
  redis.call('HSET', meta, 'turns', string.format('%.6f', here - 1), 'turns_at', string.format('%d', now))
  redis.call('HSET', shared, 'turns', string.format('%.6f', everywhere - 1), 'turns_at', string.format('%d', now))
  local ends = string.format('%d', now + tonumber(ARGV[4]))
  redis.call('SET', KEYS[4], ARGV[3] .. ' ' .. ends, 'PXAT', redis.call('HGET', meta, 'gone_at'))
  return {epoch, tonumber(ends), now}
end

return {epoch, now >= opens and 1 or 0, math.ceil(rate * boost), drawn[1], late[1], math.floor(line[1]),
  drawn[2], late[2], math.floor(line[2]), drawn[3], late[3], math.floor(line[3])}
