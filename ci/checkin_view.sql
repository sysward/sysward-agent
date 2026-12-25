-- Run once as the database owner. Provision the dedicated login separately.
BEGIN;
CREATE SCHEMA sysward_release;
REVOKE ALL ON SCHEMA sysward_release FROM PUBLIC;

CREATE VIEW sysward_release.active_agents WITH (security_barrier = true) AS
SELECT encode(sha256(convert_to(organization_id::text || '/' || id::text, 'UTF8')), 'hex') AS identity,
       extract(epoch FROM last_report_at AT TIME ZONE 'UTC') AS reported
FROM public.agents
WHERE deleted_at IS NULL
  AND last_report_at BETWEEN (now() AT TIME ZONE 'UTC') - interval '15 minutes'
                         AND (now() AT TIME ZONE 'UTC');

REVOKE ALL ON sysward_release.active_agents FROM PUBLIC;
GRANT USAGE ON SCHEMA sysward_release TO sysward_release_reader;
GRANT SELECT ON sysward_release.active_agents TO sysward_release_reader;
COMMIT;
