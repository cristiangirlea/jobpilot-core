-- Text of an address with plus signs and percent-encoded characters decoded: printable ASCII, and the longer sequences
-- that are well-formed UTF-8. Anything else stays as written.
CREATE OR REPLACE FUNCTION query_decoded(raw text) RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT coalesce(string_agg(CASE WHEN part[1]='+' THEN ' ' WHEN length(part[1])>1 THEN convert_from(decode(replace(part[1], '%', ''), 'hex'), 'UTF8') ELSE part[1] END, '' ORDER BY n), '')
    FROM regexp_matches(raw, '%[2-7][0-9A-Fa-f]|%(?:C[2-9A-F]|D[0-9A-F])%[89AB][0-9A-F]'
        || '|%(?:E0%[AB]|E[1-9ABCEF]%[89AB]|ED%[89])[0-9A-F]%[89AB][0-9A-F]'
        || '|%(?:F0%[9AB]|F[1-3]%[89AB]|F4%8)[0-9A-F](?:%[89AB][0-9A-F]){2}|.', 'gi') WITH ORDINALITY x(part, n)
$$;

-- The first value of an address's query parameter as the API's form reader finds it: a pair with a semicolon or a
-- broken escape is no parameter, and one without a value is empty.
CREATE OR REPLACE FUNCTION query_value(raw text, name text) RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT query_decoded(substring(pair from '=(.*)$'))
    FROM unnest(string_to_array(substring(split_part(raw, '#', 1) from '\?(.*)$'), '&')) WITH ORDINALITY x(pair, n)
    WHERE pair !~ ';|%(?![0-9A-Fa-f]{2})' AND query_decoded(split_part(pair, '=', 1)) = name ORDER BY n LIMIT 1
$$;

-- The posting an address leads to, in the words of history_posting_key, found as the API's form reader finds it: http
-- counts as https, the path is decoded before it is read, and an embedded form names its posting in the query. It runs
-- for every application a user has, so an address that is plain already is not taken apart.
CREATE OR REPLACE FUNCTION exact_posting_key(raw text) RETURNS text LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    address text := btrim(raw, E' \t\r\n');
    part text[];
    host text;
    path text;
    named text[];
BEGIN
    IF split_part(split_part(address, '#', 1), '?', 1) !~ '[%@]' AND strpos(address, '/embed/job_app')=0 AND history_posting_key(address)<>'' THEN
        RETURN history_posting_key(address);
    END IF;
    part := regexp_match(address, '^https?://(?:[^/?#]*@)?([^/?#]*)([^?#]*)', 'i');
    host := lower(part[1]);
    IF host IS NULL OR host !~ '\.(greenhouse\.io|lever\.co|ashbyhq\.com|smartrecruiters\.com|recruitee\.com)$' OR part[2] ~ '%(?![0-9A-Fa-f]{2})' THEN
        RETURN '';
    END IF;
    path := query_decoded(replace(part[2], '+', '%2B'));
    IF host ~ '^(boards|job-boards)(\.eu)?\.greenhouse\.io$' THEN
        IF strpos(path, '/embed/job_app')>0 THEN
            named := ARRAY[query_value(address, 'for'), query_value(address, 'token')];
            IF named[1] !~ '^[^/]+$' OR named[2] !~ '^[0-9]+$' THEN
                RETURN '';
            END IF;
        ELSE
            named := regexp_match(path, '^/([^/]+)/jobs/([0-9]+)', 'i');
        END IF;
        RETURN coalesce('greenhouse:' || lower(named[1]) || '/jobs/' || named[2], '');
    ELSIF host IN ('jobs.lever.co', 'jobs.ashbyhq.com') THEN
        named := regexp_match(path, '^/*([^/]+)/+([^/]+)');
        RETURN coalesce(CASE host WHEN 'jobs.lever.co' THEN 'lever:' ELSE 'ashby:' END || lower(named[1] || '/' || named[2]), '');
    ELSIF host='jobs.smartrecruiters.com' THEN
        named := regexp_match(path, '^/*([^/]+)/+([0-9]+)');
        RETURN coalesce('smartrecruiters:' || lower(named[1]) || '/' || named[2], '');
    ELSIF host ~ '^[a-z0-9-]+\.recruitee\.com$' THEN
        named := regexp_match(path, '^(?:/[a-z]{2}(?:-[a-z]{2})?)?/o/([^/]+)', 'i');
        RETURN coalesce('recruitee:' || host || '/o/' || lower(named[1]), '');
    END IF;
    RETURN '';
END $$;

-- The posting a form read for an application belongs to, in the words of history_posting_key: a board's posting shown
-- on the employer's own site is named by its form, not by its address. Only Greenhouse forms carry both parts; any
-- other is named by the address it was read from.
CREATE OR REPLACE FUNCTION form_posting_key(form jsonb) RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN form->>'provider'='greenhouse' AND form->>'board'<>'' AND form->>'job_id'<>''
        THEN 'greenhouse:' || lower(form->>'board') || '/jobs/' || (form->>'job_id')
        ELSE coalesce(exact_posting_key(form->>'apply_url'), '') END
$$;

CREATE OR REPLACE FUNCTION address_posting_key(j jobs) RETURNS text LANGUAGE sql STABLE AS $$
    SELECT coalesce(exact_posting_key(coalesce(nullif(j.employer_url, ''), j.apply_url)), '')
$$;

-- The posting an entry was sent to, kept when the entry is prepared again and its form replaced.
ALTER TABLE application_outbox ADD COLUMN IF NOT EXISTS attempted_posting TEXT NOT NULL DEFAULT '';

-- The posting a listing leads to: by the form given, which is what is sent, else by its address, the form last read or
-- the attempt made. A repost can change the address after a form was read.
CREATE OR REPLACE FUNCTION job_posting_key(for_user uuid, j jobs, form jsonb DEFAULT NULL) RETURNS text LANGUAGE sql STABLE AS $$
    SELECT coalesce(nullif(form_posting_key(form), ''), nullif(address_posting_key(j), ''),
        (SELECT coalesce(nullif(form_posting_key(o.form), ''), o.attempted_posting) FROM application_outbox o WHERE o.user_id=for_user AND o.job_id=j.id), '')
$$;

UPDATE application_outbox o SET attempted_posting=job_posting_key(o.user_id, j, o.form) FROM jobs j
WHERE j.id=o.job_id AND o.submit_attempted_at IS NOT NULL AND o.attempted_posting='' AND job_posting_key(o.user_id, j, o.form)<>'';

-- The posting an application was made to, kept from the moment it is marked made: a repost can change the job's later.
-- It is the one the job's address, which the user is given, leads to then, else the one of its prepared form. Of
-- applications from before this column either may be meant, so both are kept.
ALTER TABLE applications ADD COLUMN IF NOT EXISTS applied_postings TEXT[] NOT NULL DEFAULT '{}';

CREATE OR REPLACE FUNCTION applied_posting_key(for_user uuid, for_job uuid) RETURNS text LANGUAGE sql STABLE AS $$
    SELECT coalesce(nullif(address_posting_key(j), ''), form_posting_key(o.form), '')
    FROM jobs j LEFT JOIN application_outbox o ON o.user_id=for_user AND o.job_id=j.id WHERE j.id=for_job
$$;

CREATE OR REPLACE FUNCTION keep_applied_posting() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status IN ('draft', 'ready') THEN
        NEW.applied_postings := '{}';
    ELSIF NEW.status<>'withdrawn' AND NEW.applied_postings='{}' AND (TG_OP='INSERT' OR OLD.status IN ('draft', 'ready', 'withdrawn')) THEN
        NEW.applied_postings := array_remove(ARRAY[applied_posting_key(NEW.user_id, NEW.job_id)], '');
    END IF;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER keep_applied_posting BEFORE INSERT OR UPDATE OF status ON applications
    FOR EACH ROW EXECUTE FUNCTION keep_applied_posting();

UPDATE applications a SET applied_postings=array_remove(ARRAY(SELECT DISTINCT coalesce(p, '') FROM jobs j
    LEFT JOIN application_outbox o ON o.user_id=a.user_id AND o.job_id=j.id
    CROSS JOIN LATERAL unnest(ARRAY[address_posting_key(j), form_posting_key(o.form)]) p WHERE j.id=a.job_id), '')
WHERE a.applied_postings='{}' AND a.status NOT IN ('draft', 'ready')
    AND EXISTS (SELECT 1 FROM application_history_recorded r WHERE r.fact_id=a.id::text AND r.user_id=a.user_id);

-- One application the user already made to a job, or no row: this job's own (kind 1), one to the same posting listed
-- as another job or imported (2), or a send to such a listing that may have reached the employer (3). A title never
-- names a posting. An application moved back to draft or ready counts as not made, and the active filter's lookback
-- bounds the second kind as it does in the history rule. form is the one just read for the job, if any.
CREATE OR REPLACE FUNCTION earlier_application(for_user uuid, for_job uuid, form jsonb DEFAULT NULL)
RETURNS TABLE (kind int, title text, company text) LANGUAGE sql STABLE AS $$
    WITH this AS (
        SELECT job_posting_key(for_user, j, form) AS posting,
            (SELECT history_cutoff(p.history_lookback, p.history_cutoff_date, (now() AT TIME ZONE 'UTC')::date)
                FROM filter_presets p WHERE p.user_id=for_user AND p.active ORDER BY p.created_at DESC, p.id LIMIT 1) AS cutoff
        FROM jobs j WHERE j.id=for_job)
    SELECT made.kind, made.title, made.company FROM (
        SELECT 1 AS kind, r.title, r.entry->>'employer' AS company
        FROM application_history_recorded r
        WHERE r.user_id=for_user AND r.job_id=for_job AND r.entry->>'status' NOT IN ('draft', 'ready')
        UNION ALL
        SELECT 2, f.title, f.entry->>'employer'
        FROM this CROSS JOIN (
            SELECT exact_posting_key(i.posting_url) AS posting, i.title, i.applied_day, i.entry FROM application_history_imported i WHERE i.user_id=for_user
            UNION ALL
            -- A confirmed send went where its form did, whatever the job's address says since. One made by hand counts
            -- for the posting it was made to and the one the job leads to now, never for where an attempt went.
            SELECT p.posting, r.title, r.applied_day, r.entry
            FROM application_history_recorded r
            JOIN applications a ON a.user_id=r.user_id AND a.job_id=r.job_id
            LEFT JOIN application_outbox o ON o.user_id=r.user_id AND o.job_id=r.job_id AND o.sent_at IS NOT NULL AND o.attempted_posting<>''
            CROSS JOIN LATERAL unnest(CASE WHEN o.id IS NULL THEN a.applied_postings || applied_posting_key(for_user, r.job_id) ELSE ARRAY[o.attempted_posting] END) p(posting)
            WHERE r.user_id=for_user AND r.job_id<>for_job AND r.entry->>'status' NOT IN ('draft', 'ready')
        ) f
        WHERE this.posting<>'' AND f.posting=this.posting
            AND (this.cutoff IS NULL OR f.applied_day IS NULL OR f.applied_day>=this.cutoff)
        UNION ALL
        SELECT CASE WHEN o.sent_at IS NULL THEN 3 ELSE 2 END, j.title, j.company
        FROM this CROSS JOIN application_outbox o JOIN jobs j ON j.id=o.job_id
        WHERE o.user_id=for_user AND o.job_id<>for_job AND o.submit_attempted_at IS NOT NULL
            -- Whatever its application says since: the employer has a confirmed one.
            AND (o.sent_at IS NULL OR this.cutoff IS NULL OR (o.sent_at AT TIME ZONE 'UTC')::date>=this.cutoff)
            AND this.posting<>'' AND this.posting=coalesce(nullif(o.attempted_posting, ''), job_posting_key(for_user, j))
    ) made ORDER BY made.kind, made.title LIMIT 1;
$$;

-- As in 041, and a posting already applied to through another listing leaves nothing to finish, be it the one the
-- prepared form is for or the one the job leads to now.
CREATE OR REPLACE FUNCTION handed_back_waits(o application_outbox) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT o.status = 'failed'
        AND EXISTS (SELECT 1 FROM jobs j WHERE j.id = o.job_id AND j.closed_at IS NULL)
        AND NOT EXISTS (SELECT 1 FROM effective_job_matches m WHERE m.user_id = o.user_id AND m.job_id = o.job_id AND m.rejected)
        AND NOT EXISTS (SELECT 1 FROM applications a WHERE a.user_id = o.user_id AND a.job_id = o.job_id AND a.status NOT IN ('draft', 'ready'))
        AND NOT EXISTS (SELECT 1 FROM application_history_recorded r WHERE r.user_id = o.user_id AND r.job_id = o.job_id)
        AND NOT EXISTS (SELECT 1 FROM earlier_application(o.user_id, o.job_id, o.form))
        AND NOT EXISTS (SELECT 1 FROM earlier_application(o.user_id, o.job_id));
$$;
