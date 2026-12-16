-- Correct counters only if the values read by the caller have not moved.
-- KEYS: available, reserved
-- ARGV: observed available, observed reserved, expected available, expected reserved
local available = redis.call('GET', KEYS[1]) or '0'
local reserved = redis.call('GET', KEYS[2]) or '0'
if available ~= ARGV[1] or reserved ~= ARGV[2] then
    return 0
end
redis.call('SET', KEYS[1], ARGV[3])
redis.call('SET', KEYS[2], ARGV[4])
return 1
