-- reserve.lua: admit one reservation, including idempotency and the user limit.
-- KEYS[1] = {sale:<id>}:available
-- KEYS[2] = {sale:<id>}:reserved
-- KEYS[3] = {sale:<id>}:res:<reservation-id>
-- KEYS[4] = {sale:<id>}:idem:<user>:<idempotency-key>
-- KEYS[5] = {sale:<id>}:user:<user>
-- KEYS[6] = {sale:<id>}:expiry
-- ARGV = user-id, reservation-id, idempotency-key, ttl-seconds, expires-at
-- Returns 1 reserved, 2 duplicate, -1 sold out, -2 user limit.

if ARGV[3] ~= '' then
    local claimed = redis.call('SET', KEYS[4], ARGV[2], 'NX')
    if not claimed then
        return {2, redis.call('GET', KEYS[4])}
    end
end

if redis.call('SCARD', KEYS[5]) > 0 then
    if ARGV[3] ~= '' then redis.call('DEL', KEYS[4]) end
    return {-2}
end

local available = tonumber(redis.call('GET', KEYS[1]))

if not available or available <= 0 then
    if ARGV[3] ~= '' then redis.call('DEL', KEYS[4]) end
    return {-1}
end

redis.call('DECR', KEYS[1])
redis.call('INCR', KEYS[2])
redis.call('HSET', KEYS[3], 'state', 'reserved', 'user_id', ARGV[1], 'expires_at', ARGV[5])
redis.call('EXPIRE', KEYS[3], ARGV[4])
redis.call('SADD', KEYS[5], ARGV[2])
redis.call('ZADD', KEYS[6], ARGV[5], ARGV[2])
return {1, ARGV[2]}
