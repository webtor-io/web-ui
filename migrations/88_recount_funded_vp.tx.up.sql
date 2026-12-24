-- funded_vp used to be added to and subtracted from, and could part from the
-- pledges: one that had lost its points was subtracted again when it was
-- removed, and two made at once counted as one. A resource left short was
-- marked expired, and deleted a week later, with a member still paying for it.
--
-- Counts it from the funded pledges, and takes the mark off a resource they
-- cover; funded_at starts anew, as when points come back. Resources with no
-- funded pledge are left to the reaper.
--
-- .tx. and lock_timeout as in 80: a pledge being made holds its row. After 3 s
-- it gives up and the version stays 87.
SET LOCAL lock_timeout = '3s';
UPDATE vault.resource r
SET funded_vp = p.funded
FROM (SELECT resource_id, sum(amount) AS funded FROM vault.pledge WHERE funded GROUP BY resource_id) p
WHERE p.resource_id = r.resource_id AND r.funded_vp <> p.funded;
UPDATE vault.resource r
SET expired = false, expired_at = NULL, funded = true, funded_at = now()
WHERE r.expired AND r.funded_vp >= r.required_vp
	AND EXISTS (SELECT 1 FROM vault.pledge p WHERE p.resource_id = r.resource_id AND p.funded);
