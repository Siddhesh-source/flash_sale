-- confirm.lua: RESERVED -> CONFIRMED, once.
-- KEYS[1] = {sale:<id>}:reserved
-- KEYS[2] = {sale:<id>}:res:<reservation-id>
-- KEYS[3] = {sale:<id>}:user:<user>
-- ARGV = reservation-id, user-id
-- Returns 1 transitioned, 2 already confirmed, 0 invalid state.

local state = redis.call('HGET', KEYS[2], 'state')
if state == 'confirmed' then
    return 2
end
if state ~= 'reserved' then
    return 0
end

local reserved = tonumber(redis.call('GET', KEYS[1])) or 0
if reserved <= 0 then
    return 0
end

redis.call('DECR', KEYS[1])
redis.call('HSET', KEYS[2], 'state', 'confirmed')
redis.call('SREM', KEYS[3], ARGV[1])

return 1
