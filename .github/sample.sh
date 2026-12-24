#!/bin/sh
# Samples the machine for the first 30 seconds of a load test: what uses the
# processors, and what the database connections of the server wait for.
psql "$DATABASE_URL" -qAt -F ' ' <<'SQL' | sed 's/^/db /' &
SELECT format('SELECT to_char(clock_timestamp(), ''MI:SS''), string_agg(what || ''='' || n, '' '' ORDER BY n DESC) FROM (
  SELECT CASE WHEN state = ''active'' THEN coalesce(wait_event_type || ''/'' || wait_event, ''running'') ELSE state END AS what, count(*) AS n
  FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() GROUP BY 1) s')
\gset q_
\pset pager off
:q_format \watch interval=0.5 count=60
SQL
top -b -d 2 -n 15 | awk '/^top/ {print "cpu --", $3} /^%Cpu/ {print "cpu", $0} $9+0 >= 5 && $1+0 > 0 {print "cpu ", $9, $12}'
wait
