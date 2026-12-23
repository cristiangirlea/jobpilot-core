-- The file a sent application carried: document id, name and SHA-256, kept when the CV is deleted. The three are
-- empty when the form took no CV; the column is NULL for an application sent before this was recorded.
ALTER TABLE application_outbox ADD COLUMN IF NOT EXISTS sent_cv jsonb;

-- An uploaded CV chosen for one application is kept when it is prepared again, so the old advice no longer holds.
UPDATE application_outbox SET blockers = array_replace(blockers,
    'Your CV is no longer approved. Approve it again, or prepare this application again to attach another.',
    'The uploaded CV this application carries is not approved. Approve it, or choose another CV for this application.')
WHERE 'Your CV is no longer approved. Approve it again, or prepare this application again to attach another.' = ANY(blockers);

-- As in 030, with the file that was sent rather than what is stored now.
CREATE OR REPLACE VIEW application_history_recorded AS
SELECT a.user_id, a.id::text AS fact_id, a.job_id, j.company_normalized AS company_key,
    coalesce(nullif(j.employer_url, ''), j.apply_url) AS posting_url, j.title, (made.first_at AT TIME ZONE 'UTC')::date AS applied_day,
    jsonb_strip_nulls(jsonb_build_object('id', a.id::text, 'job_id', a.job_id::text, 'employer', j.company, 'title', j.title,
        'requisition', '', 'canonical_url', '',
        'applied_at', coalesce(to_char(made.first_at AT TIME ZONE 'UTC', 'YYYY-MM-DD'), ''),
        'outcome_at', CASE WHEN a.status IN ('interview', 'rejected', 'offer', 'withdrawn')
            THEN to_char(a.status_changed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD') ELSE '' END,
        'status', a.status, 'source', 'JobPilot', 'evidence_kind', 'application_event', 'evidence_ref', 'application:' || a.id,
        'cv', (SELECT jsonb_strip_nulls(jsonb_build_object('document_id', coalesce(o.sent_cv->>'document_id', o.cv_document_id::text),
                'filename', coalesce(o.sent_cv->>'filename', (SELECT c.filename FROM cv_documents c WHERE c.id = o.cv_document_id AND c.user_id = o.user_id)),
                'fingerprint', o.sent_cv->>'fingerprint',
                'version_at', o.sent_cv_updated_at))
            FROM application_outbox o
            WHERE o.user_id = a.user_id AND o.application_id = a.id AND o.status = 'sent' AND coalesce(o.sent_cv->>'document_id', o.cv_document_id::text) <> ''
            LIMIT 1))) AS entry
FROM applications a
JOIN jobs j ON j.id = a.job_id
LEFT JOIN LATERAL (SELECT min(e.created_at) AS first_at FROM application_events e
    WHERE e.application_id = a.id AND e.user_id = a.user_id AND e.to_status IN ('applied', 'interview', 'rejected', 'offer')) made ON true
WHERE a.status IN ('applied', 'interview', 'rejected', 'offer') OR made.first_at IS NOT NULL;
