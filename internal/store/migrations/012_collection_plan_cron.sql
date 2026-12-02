-- Collection plans can keep the legacy fixed interval or follow a cron
-- expression evaluated in an explicit IANA timezone.

ALTER TABLE collection_plans
    ADD COLUMN schedule_type TEXT NOT NULL DEFAULT 'interval',
    ADD COLUMN cron_expression TEXT NOT NULL DEFAULT '',
    ADD COLUMN cron_timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai';

ALTER TABLE collection_plans
    ADD CONSTRAINT collection_plans_schedule_type_check
    CHECK (schedule_type IN ('interval', 'cron'));
