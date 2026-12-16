-- Claim due reservations and return held stock for RESERVED hashes.
-- KEYS: available, reserved, expiry
-- ARGV: now unix seconds, maximum reservations
local ids = redis.call('ZRANGEBYSCORE', KEYS[3], '-inf', ARGV[1], 'LIMIT', 0, ARGV[2])
for _, reservation_id in ipairs(ids) do
    redis.call('ZREM', KEYS[3], reservation_id)
    local reservation_key = string.gsub(KEYS[3], ':expiry$', ':res:' .. reservation_id)
    if redis.call('HGET', reservation_key, 'state') == 'reserved' then
        local user_id = redis.call('HGET', reservation_key, 'user_id')
        redis.call('INCR', KEYS[1])
        redis.call('DECR', KEYS[2])
        redis.call('HSET', reservation_key, 'state', 'expired')
        if user_id then
            redis.call('SREM', string.gsub(KEYS[3], ':expiry$', ':user:' .. user_id), reservation_id)
        end
    end
end
return ids
