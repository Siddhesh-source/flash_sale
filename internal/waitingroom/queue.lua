-- One hash per run says how many tickets were given out and how far each lane
-- has moved. Nothing is kept per waiting person: only a count per address, and
-- a turn for those who took theirs.
--
-- A line moves at a fixed rate, but never past the last ticket, so a quiet
-- spell cannot save up turns for a later burst. The back lane gets only what
-- the front lane leaves. When most people have gone home and few turns are
-- taken, the line doubles its speed every ten seconds, or those still waiting
-- would sit behind empty places. Lines move whenever anyone calls this script, so there
-- is no worker to crash.
--
-- The hash tag in the keys puts one run on one node.
local meta, action, rate = KEYS[1], ARGV[1], tonumber(ARGV[2])

local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)

if action == 'join' and redis.call('EXISTS', meta) == 0 then
  redis.call('HSET', meta, 'opens_at', ARGV[3], 'epoch', ARGV[4], 'gone_at', ARGV[5])
  redis.call('PEXPIREAT', meta, ARGV[5])
end
local fields = redis.call('HMGET', meta, 'opens_at', 'epoch', 'moved', 'line0', 'line1', 'drawn0', 'drawn1', 'late0', 'late1', 'speed', 'step_at', 'taken')
local opens = tonumber(fields[1] or '')
if not opens then
  return {0}
end
local epoch = tonumber(fields[2])

if action == 'join' then
  -- KEYS[2] counts the tickets of this address, ARGV[6] is how many go in front.
  local nth = redis.call('INCR', KEYS[2])
  if nth == 1 then
    redis.call('PEXPIREAT', KEYS[2], ARGV[5])
  end
  local lane = nth > tonumber(ARGV[6]) and 1 or 0
  if now < opens then
    redis.call('HINCRBY', meta, 'drawn' .. lane, 1)
    return {epoch, lane, 0}
  end
  return {epoch, lane, redis.call('HINCRBY', meta, 'late' .. lane, 1)}
end

local drawn = {tonumber(fields[6] or '0'), tonumber(fields[7] or '0')}
local late = {tonumber(fields[8] or '0'), tonumber(fields[9] or '0')}
local line = {tonumber(fields[4] or '0'), tonumber(fields[5] or '0')}
local speed = math.max(rate, tonumber(fields[10] or rate))
if now >= opens then
  local due = math.max(0, now - tonumber(fields[3] or opens)) * speed / 1000
  for i = 1, 2 do
    local moved = math.max(0, math.min(drawn[i] + late[i] - line[i], due))
    line[i], due = line[i] + moved, due - moved
  end
  local step = now - tonumber(fields[11] or opens)
  if step >= 10000 then
    local used = tonumber(fields[12] or '0') / (rate * step / 1000)
    if used < 0.5 then
      speed = math.min(speed * 2, rate * 1000)
    elseif used > 1 then
      speed = math.max(speed / 2, rate)
    end
    if line[1] >= drawn[1] + late[1] and line[2] >= drawn[2] + late[2] then
      speed = rate -- nobody is left waiting
    end
    redis.call('HSET', meta, 'speed', string.format('%.6f', speed), 'step_at', string.format('%d', now), 'taken', 0)
  end
  redis.call('HSET', meta, 'line0', string.format('%.6f', line[1]), 'line1', string.format('%.6f', line[2]), 'moved', string.format('%d', now))
end

if action == 'turn' then
  -- KEYS[2] is this user's turn, ARGV[3] names the ticket, ARGV[4] is how long
  -- a turn lasts. The value is the ticket, a space, and when the turn ends.
  local turn = redis.call('GET', KEYS[2])
  if turn then
    local ticket, ends = string.match(turn, '^(%S+) (%d+)$')
    if tonumber(ends) > now or ticket == ARGV[3] then
      return {epoch, tonumber(ends), now}
    end
  end
  -- People whose place has passed may come back all at once. This keeps them
  -- to one and a half times the rate, after a short burst.
  local most = math.max(1, 2 * rate)
  local bucket = redis.call('HMGET', meta, 'turns', 'turns_at')
  local left = math.min(most, tonumber(bucket[1] or most) + (now - tonumber(bucket[2] or now)) * 1.5 * rate / 1000)
  if left < 1 then
    return {epoch, 0, now}
  end
  redis.call('HINCRBY', meta, 'taken', 1)
  redis.call('HSET', meta, 'turns', string.format('%.6f', left - 1), 'turns_at', string.format('%d', now))
  local ends = string.format('%d', now + tonumber(ARGV[4]))
  redis.call('SET', KEYS[2], ARGV[3] .. ' ' .. ends, 'PXAT', redis.call('HGET', meta, 'gone_at'))
  return {epoch, tonumber(ends), now}
end

return {epoch, now >= opens and 1 or 0, drawn[1], late[1], math.floor(line[1]), drawn[2], late[2], math.floor(line[2]), math.ceil(speed)}
