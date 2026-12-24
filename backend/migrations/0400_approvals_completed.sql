-- An approval is carried out by a job after it is decided. This says when that job was finished
-- with it, so a job that runs twice acts once even where no outside action is recorded.
alter table approvals add column completed_at timestamptz;
