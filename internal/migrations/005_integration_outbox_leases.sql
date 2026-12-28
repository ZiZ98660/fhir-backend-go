-- Add lease columns and state guards so outbound delivery runs outside any DB transaction.
ALTER TABLE integration_delivery_jobs
    ADD COLUMN locked_until TIMESTAMPTZ,
    ADD COLUMN lease_token TEXT;

ALTER TABLE integration_delivery_jobs
    DROP CONSTRAINT integration_delivery_jobs_state_check,
    ADD CONSTRAINT integration_delivery_jobs_state_check
        CHECK (state IN ('pending', 'in_progress', 'delivered', 'failed')),
    ADD CONSTRAINT integration_delivery_jobs_lease_check
        CHECK (
            (
                state = 'in_progress'
                AND locked_until IS NOT NULL
                AND lease_token IS NOT NULL
                AND length(btrim(lease_token)) > 0
            )
            OR (
                state <> 'in_progress'
                AND locked_until IS NULL
                AND lease_token IS NULL
            )
        );

CREATE INDEX integration_delivery_jobs_in_progress_idx
    ON integration_delivery_jobs (locked_until)
    WHERE state = 'in_progress';
