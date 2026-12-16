-- compensate.lua: RESERVED -> RELEASED after Postgres refused a hold.
-- KEYS[1] = {sale:<id>}:available
-- KEYS[2] = {sale:<id>}:reserved
-- KEYS[3] = {sale:<id>}:res:<reservation-id>
-- KEYS[4] = {sale:<id>}:user:<user>
-- ARGV = reservation-id, user-id
-- Returns 1 transitioned, 0 invalid or already compensated.

if redis.call('HGET', KEYS[3], 'state') ~= 'reserved' then
    return 0
end

redis.call('INCR', KEYS[1])
redis.call('DECR', KEYS[2])
redis.call('HSET', KEYS[3], 'state', 'released')
redis.call('SREM', KEYS[4], ARGV[1])
return 1
