-- A waiting CV's notification opens that CV: the CV page lists at most 100, approved ones first.
CREATE OR REPLACE FUNCTION notification_open_cv(c cv_documents, since timestamptz DEFAULT now())
RETURNS void LANGUAGE sql AS $$
    SELECT notification_open(c.user_id, 'cv', c.id::text,
        'Approve the ' || CASE WHEN c.kind = 'tailored' THEN 'tailored CV' ELSE 'CV' END || ': ' || COALESCE(NULLIF(c.label, ''), NULLIF(c.filename, ''), 'untitled'),
        jsonb_build_object('cv_kind', c.kind, 'label', c.label, 'filename', c.filename, 'href', '/cv?open=' || c.id),
        since);
$$;

UPDATE notifications SET detail = jsonb_set(detail, '{href}', to_jsonb('/cv?open=' || subject_id))
WHERE kind = 'cv' AND resolved_at IS NULL AND detail->>'href' = '/cv';
