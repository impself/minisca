ALTER TABLE outbox_events ADD COLUMN lease_fencing_token BIGINT;

CREATE UNIQUE INDEX outbox_events_lease_recovery_uidx
    ON outbox_events(work_id, lease_fencing_token)
    WHERE lease_fencing_token IS NOT NULL;
