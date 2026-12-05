-- Enforce bidirectional transformation invariants and non-empty resource IDs.
ALTER TABLE integration_messages
    DROP CONSTRAINT integration_messages_transformation_check,
    ADD CONSTRAINT integration_messages_transformation_check
        CHECK (
            (
                state = 'transformed'
                AND patient_id IS NOT NULL
                AND order_key IS NOT NULL
                AND transformation_bundle IS NOT NULL
                AND observation_id IS NOT NULL
                AND length(btrim(observation_id)) > 0
                AND diagnostic_report_id IS NOT NULL
                AND length(btrim(diagnostic_report_id)) > 0
                AND transformed_at IS NOT NULL
            )
            OR (
                state <> 'transformed'
                AND transformation_bundle IS NULL
                AND observation_id IS NULL
                AND diagnostic_report_id IS NULL
                AND transformed_at IS NULL
            )
        );
