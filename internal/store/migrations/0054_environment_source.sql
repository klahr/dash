-- Environment sources: an environment's six overlapping settings (trigger,
-- release_tags_only, final_releases_only, wait_for_build, require_live_on,
-- require_tests) become where what deploys there comes from, "source"
-- (main, releases, or promote from "promote_from"), "include_prereleases"
-- and "auto_deploy" (Deploys on its own); require_tests stays for source
-- main only. Its build command goes into its deploy command. It is
-- model.UpgradeLegacy and model.MergeBuildCommand in SQL
-- (TestEnvironmentSourceMigration checks they agree):
--
--   require_live_on X           → promote from X, not on its own
--   trigger release, or release tags only
--                               → releases; pre-releases included unless
--                                 final_releases_only; on its own with
--                                 trigger release
--   else                        → main; on its own with trigger merge
--
-- wait_for_build goes: every release deploy waits for its release build.
-- An environment that has a source already is left as it is.
--
-- What changed that its people should know is kept in
-- environment_upgrade_notes (model.EnvUpgradeNote kinds): environments
-- whose old settings kept them from ever deploying on their own
-- (never_deployed), that deployed release tags on their own and promote by
-- hand now (no_longer_automatic), and that needed passing tests and don't
-- take main any more (tests_dropped).
-- Safe to run again (tests step user_version back and migrate once more).

CREATE TABLE IF NOT EXISTS environment_upgrade_notes (
	project_id  TEXT NOT NULL,
	environment TEXT NOT NULL,
	kind        TEXT NOT NULL,
	PRIMARY KEY (project_id, environment, kind)
);

WITH envs AS (
	SELECT p.id AS pid,
		json_extract(e.value, '$.name') AS name,
		COALESCE(NULLIF(lower(trim(COALESCE(json_extract(e.value, '$.trigger'), ''))), ''), 'manual') AS t,
		COALESCE(json_extract(e.value, '$.release_tags_only'), 0) AS rto,
		COALESCE(json_extract(e.value, '$.wait_for_build'), 0) AS wfb,
		lower(trim(COALESCE(json_extract(e.value, '$.require_live_on'), ''))) AS lo,
		COALESCE(json_extract(e.value, '$.require_tests'), 0) AS rt,
		json_extract(e.value, '$.source') IS NULL AS old
	FROM projects p, json_each(p.data, '$.environments') e
), olds AS (
	-- same_moment: it took release tags live on an environment that
	-- deployed them at the same moment, so they never were live there yet.
	SELECT e.pid, e.name, e.t, e.rto, e.lo, e.rt,
		(e.lo <> '' AND e.t = 'release' AND COALESCE(s.t, 'manual') = 'release'
			AND NOT (e.wfb AND NOT COALESCE(s.wfb, 0))) AS same_moment
	FROM envs e LEFT JOIN envs s ON s.pid = e.pid AND s.name = e.lo
	WHERE e.old
)
INSERT OR IGNORE INTO environment_upgrade_notes (project_id, environment, kind)
	SELECT pid, name, 'never_deployed' FROM olds
		WHERE (lo <> '' AND t = 'merge') OR (lo = '' AND t = 'merge' AND rto) OR same_moment
	UNION ALL
	SELECT pid, name, 'no_longer_automatic' FROM olds
		WHERE lo <> '' AND t = 'release' AND NOT same_moment
	UNION ALL
	SELECT pid, name, 'tests_dropped' FROM olds
		WHERE rt AND (lo <> '' OR t = 'release' OR rto);

UPDATE projects SET data = json_set(data, '$.environments', json((
	SELECT json_group_array(json(CASE WHEN NOT old THEN value ELSE
		-- Unset booleans and promote_from are left out, as Go leaves them.
		json_remove(
			json_set(json_remove(value, '$.trigger', '$.release_tags_only', '$.final_releases_only',
					'$.wait_for_build', '$.require_live_on', '$.build_command', '$.require_tests'),
				'$.source', src,
				'$.promote_from', lo,
				'$.include_prereleases', json('true'),
				'$.auto_deploy', json('true'),
				'$.require_tests', json('true'),
				'$.deploy_command', CASE WHEN build = '' THEN deploy ELSE
					'# Build (this was the environment''s build command): skipped when DASH_ARTIFACT hands over a built artifact' || char(10) ||
					'if [ -z "${DASH_ARTIFACT:-}" ]; then' || char(10) || '(' || char(10) ||
					build || char(10) || ') || exit $?' || char(10) || 'fi' || char(10) || deploy END),
			CASE WHEN src = 'promote' THEN '$.__keep' ELSE '$.promote_from' END,
			CASE WHEN src = 'releases' AND NOT (t = 'release' AND fro) THEN '$.__keep' ELSE '$.include_prereleases' END,
			CASE WHEN (src = 'releases' AND t = 'release') OR (src = 'main' AND t = 'merge') THEN '$.__keep' ELSE '$.auto_deploy' END,
			CASE WHEN src = 'main' AND rt THEN '$.__keep' ELSE '$.require_tests' END)
		END))
	FROM (
		SELECT key, value, old, t, fro, lo, rt, build, deploy,
			CASE WHEN lo <> '' THEN 'promote' WHEN t = 'release' OR rto THEN 'releases' ELSE 'main' END AS src
		FROM (
			SELECT key, value,
				json_extract(value, '$.source') IS NULL AS old,
				COALESCE(NULLIF(lower(trim(COALESCE(json_extract(value, '$.trigger'), ''))), ''), 'manual') AS t,
				COALESCE(json_extract(value, '$.release_tags_only'), 0) AS rto,
				COALESCE(json_extract(value, '$.final_releases_only'), 0) AS fro,
				lower(trim(COALESCE(json_extract(value, '$.require_live_on'), ''))) AS lo,
				COALESCE(json_extract(value, '$.require_tests'), 0) AS rt,
				COALESCE(json_extract(value, '$.build_command'), '') AS build,
				COALESCE(json_extract(value, '$.deploy_command'), '') AS deploy
			FROM json_each(projects.data, '$.environments')
		)
		ORDER BY key
	)
)))
WHERE json_array_length(COALESCE(json_extract(data, '$.environments'), '[]')) > 0;
