-- Places are ordered by score. People who join before opening get a random
-- score; later arrivals are numbered after all of them.
--
-- "line" counts how many places from the front have been admitted. It moves
-- at a fixed rate, but never past the last person, so a quiet spell cannot
-- save up admissions for a later burst. It moves whenever anyone calls this
-- script, so there is no worker to crash.
--
-- The hash tag puts one run's keys on one node. Returns state, people ahead,
-- admission expiry in milliseconds, and whether the user has passed the code
-- check.
local places, admitted, meta = KEYS[1], KEYS[2], KEYS[3]
local verified = redis.call('EXISTS', KEYS[4])
local action, user = ARGV[1], ARGV[2]
local rate, admission = tonumber(ARGV[3]), tonumber(ARGV[4])

local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)

if action == 'join' then
  redis.call('HSETNX', meta, 'opens_at', ARGV[5])
end
local opens = tonumber(redis.call('HGET', meta, 'opens_at'))
if not opens then
  return {'absent', 0, 0, verified}
end

local line = tonumber(redis.call('HGET', meta, 'line') or '0')
if now >= opens then
  local moved = tonumber(redis.call('HGET', meta, 'moved') or opens)
  local count = redis.call('ZCARD', places)
  local new = math.min(count, line + math.max(0, now - moved) * rate / 1000)
  if math.floor(new) > math.floor(line) then
    local passed = redis.call('ZRANGE', places, math.floor(line), math.floor(new) - 1)
    for _, member in ipairs(passed) do
      redis.call('ZADD', admitted, now + admission, member)
    end
  end
  line = new
  redis.call('HSET', meta, 'line', string.format('%.6f', line), 'moved', string.format('%d', now))
end

local rank = redis.call('ZRANK', places, user)
local expires = tonumber(redis.call('ZSCORE', admitted, user) or '0')

if action == 'join' then
  if rank and expires > 0 and expires <= now then
    -- An unused turn: go to the back. This place was already counted in the
    -- line, so take it out of the count or someone would skip ahead.
    redis.call('ZREM', places, user)
    redis.call('ZREM', admitted, user)
    line = line - 1
    redis.call('HSET', meta, 'line', string.format('%.6f', line))
    rank, expires = false, 0
  end
  if not rank then
    local score = ARGV[6]
    if now >= opens then
      score = string.format('%d', 4503599627370496 + redis.call('HINCRBY', meta, 'arrivals', 1))
    end
    redis.call('ZADD', places, score, user)
    rank = redis.call('ZRANK', places, user)
  end
  for _, key in ipairs({places, admitted, meta}) do
    redis.call('PEXPIREAT', key, ARGV[7])
  end
end

if not rank then
  return {'absent', 0, 0, verified}
end
if now < opens then
  return {'waiting', 0, 0, verified}
end
if expires > now then
  return {'admitted', 0, expires, verified}
end
if expires > 0 then
  return {'lapsed', 0, 0, verified}
end
return {'queued', math.max(0, rank - math.floor(line)), 0, verified}
