// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package logging

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The closed registry of log events (C-02.FR-18, ADR-0014). Every event Muster logs is declared below with newEvent;
// code outside this package cannot create one. Levels are chosen by the reader: ERROR when someone must look within
// the hour, WARN when the line is needed for an investigation, INFO when an investigation is impossible without it.
// Each capability adds its own events; adding one is a reviewed change, and make generate rebuilds the reference page.

// ProcessStarted is the first line of every run of the server.
var ProcessStarted = newEvent("process_started", LevelInfo, "C-02",
	"The server process started, with the version and commit of the binary.",
	"version", "commit")

// LibraryMessage is a line a third-party library wrote to the standard library logger, once CaptureStdlib redirected
// it into the domain logger.
var LibraryMessage = newEvent("library_message", LevelWarn, "C-02",
	"A third-party library wrote a line of its own, such as a failed read of the process metrics.",
	"message")

// ProcessStopped is the last line of a run of the server that ended without an error.
var ProcessStopped = newEvent("process_stopped", LevelInfo, "C-02",
	"The server process stopped after a graceful shutdown.")

// ShutdownRequested is logged when the server receives SIGTERM or an interrupt and starts its graceful shutdown.
var ShutdownRequested = newEvent("shutdown_requested", LevelWarn, "C-02",
	"The server received SIGTERM or an interrupt: readiness answers 503, work in progress finishes and the listeners "+
		"drain within the grace period, in seconds.",
	"grace_seconds")

// ShutdownGraceExceeded is logged when the listeners did not drain within the grace period and were closed.
var ShutdownGraceExceeded = newEvent("shutdown_grace_exceeded", LevelWarn, "C-02",
	"Requests were still running when the shutdown grace period ended; their connections were closed.",
	"grace_seconds")

// StartupFailed is logged when the server or a subcommand stops during startup, with the reason.
var StartupFailed = newEvent("startup_failed", LevelError, "C-02",
	"Startup stopped: the database cannot be reached or fails a check, a migration failed, or a listener cannot "+
		"listen. The error says what to fix.",
	"error")

// ListenersStarted is logged once the server serves, with the address of each listener.
var ListenersStarted = newEvent("listeners_started", LevelInfo, "C-02",
	"The listeners serve and the process is ready; app and ingest are the same address when one port serves both.",
	"app", "ingest", "internal")

// ListenerFailed is logged when a listener stops serving while the process runs; the process then stops.
var ListenerFailed = newEvent("listener_failed", LevelError, "C-02",
	"A listener stopped serving with an error; the process stops so that it is restarted.",
	"listener", "error")

// DatabaseSettingsConflict is logged when a connection is configured both as a URL and as fields.
var DatabaseSettingsConflict = newEvent("database_settings_conflict", LevelWarn, "C-02",
	"A database connection is set both as a URL and as fields: the URL is used and the fields are ignored.",
	"used", "ignored")

// DatabaseConnectionSecurity reports whether a database connection is encrypted, at WARN when it is not.
var DatabaseConnectionSecurity = newEventAt([]Level{LevelInfo, LevelWarn}, "database_connection_security", "C-02",
	"Whether a database connection (main or session) is encrypted, with the sslmode in effect; WARN when it is not "+
		"encrypted, which prefer allows without an error.",
	"connection", "sslmode", "encrypted")

// MigrationsApplied is logged when muster migrate or the start-up migration applied migrations.
var MigrationsApplied = newEvent("migrations_applied", LevelInfo, "C-02",
	"Migrations were applied under the migration lock, from one schema version to another.",
	"from", "to")

// MigrationsCurrent is logged when the schema already has the newest version the binary knows.
var MigrationsCurrent = newEvent("migrations_current", LevelInfo, "C-02",
	"No migration was applied: the schema already has the newest version this binary knows.",
	"version")

// MigrationRetried is logged when a transaction of a migration ended on a deadlock or a lock timeout and runs again.
var MigrationRetried = newEvent("migration_retried", LevelWarn, "C-02",
	"A transaction of the migration to version ended on a deadlock (sqlstate 40P01) or a lock timeout (55P03), "+
		"usually with the replicas that still run during a rolling update: it was rolled back and runs again, with the "+
		"rest of the migration, after a wait of attempt seconds; the transactions of the migration that committed do "+
		"not run again. attempt is the attempt that failed, of three; when the third fails, the migration fails.",
	"version", "attempt", "sqlstate")

// SchemaAnalyzed is logged when ANALYZE ran on the tables of the schema after migrations were applied.
var SchemaAnalyzed = newEvent("schema_analyzed", LevelInfo, "C-02",
	"Migrations were applied, so ANALYZE ran on the tables of Muster's schema under the migration lock, partitioned "+
		"tables with their partitions: the planner has statistics at once instead of after autovacuum's first pass. "+
		"tables is the number of tables named, duration_ms how long it took; a table that another session held "+
		"locked is skipped.",
	"tables", "duration_ms")

// SchemaAnalyzeFailed is logged when ANALYZE after migrations failed; the migrations stay applied.
var SchemaAnalyzeFailed = newEvent("schema_analyze_failed", LevelWarn, "C-02",
	"ANALYZE of the tables of Muster's schema after migrations failed, with the error; the migrations stay applied "+
		"and the process goes on, and autovacuum analyzes the tables as they change. tables is the number of tables "+
		"named, 0 when they could not be listed.",
	"tables", "error")

// SchemaTooNew is logged when the database schema is newer than the binary knows; the process refuses to run.
var SchemaTooNew = newEvent("schema_too_new", LevelError, "C-02",
	"The database schema is newer than this binary knows, after an upgrade was rolled back: run a release that "+
		"knows the schema version.",
	"database_version", "known_version")

// SchemaTooOld is logged when the server starts on a schema older than the binary needs, without migrating.
var SchemaTooOld = newEvent("schema_too_old", LevelError, "C-02",
	"The database schema is older than this binary needs: run muster migrate or set MUSTER_MIGRATE_ON_START.",
	"database_version", "known_version")

// SchemaDirty is logged when a migration failed halfway and left the schema dirty; the process refuses to run.
var SchemaDirty = newEvent("schema_dirty", LevelError, "C-02",
	"A migration failed halfway and the schema is marked dirty at its version: repair the schema from a backup or "+
		"by hand, then clear the dirty flag in schema_migrations.",
	"database_version")

// KeyringLoaded is logged once the key canary decrypts, with the ids of the keys held and of the active key.
var KeyringLoaded = newEvent("keyring_loaded", LevelInfo, "C-02",
	"The master keys of MUSTER_SECRET_KEYS were loaded and decrypt the key canary; the ids are derived from the keys "+
		"and never reveal them.",
	"key_ids", "active_key_id")

// KeyCanaryFailed is logged when the Keyring cannot decrypt the key canary; the replica stops.
var KeyCanaryFailed = newEvent("key_canary_failed", LevelError, "C-02",
	"The master keys cannot decrypt the key canary: the active key is missing from MUSTER_SECRET_KEYS, or the keys "+
		"belong to another database. The replica stops; set the keys this database was written with.",
	"active_key_id", "key_ids", "error")

// ActiveKeyNotHeld is logged when a running replica sees an active key it does not hold; the replica stops.
var ActiveKeyNotHeld = newEvent("active_key_not_held", LevelError, "C-02",
	"The active master key is not in this replica's MUSTER_SECRET_KEYS, which happens when a key was activated while "+
		"this replica's record had expired. The replica stops; add the key to its environment.",
	"active_key_id", "key_ids", "error")

// ReplicaRecordFailed is logged when a replica cannot refresh or, at shutdown, delete its key record.
var ReplicaRecordFailed = newEvent("replica_record_failed", LevelWarn, "C-02",
	"A replica could not refresh its record of the keys it holds, usually because the database is unavailable; it "+
		"retries at the next refresh and stops counting as live once the record is older than replica.live_expiry. "+
		"At shutdown, the record could not be deleted; it stops counting as live after replica.live_expiry.",
	"replica", "error")

// KeyActivated is logged once `muster secrets rotate-key` committed the activation of a master key.
var KeyActivated = newEvent("key_activated", LevelWarn, "C-20",
	"muster secrets rotate-key activated a master key: every Secret and the key canary are now encrypted with it, the "+
		"replicas switch to it and the Leader re-signs the buttons of the open Root messages. The old key stays in "+
		"MUSTER_SECRET_KEYS until the Keyring shows it as removable.",
	"from", "to", "actor")

// KeySwitched is logged by each replica that switched to a newly activated master key without a restart.
var KeySwitched = newEvent("key_switched", LevelInfo, "C-20",
	"This replica switched to the active master key without a restart, after muster secrets rotate-key activated it: "+
		"it now encrypts and signs with that key.",
	"active")

// OrganizationCreated is logged when the first start creates the Organization with its defaults.
var OrganizationCreated = newEvent("organization_created", LevelInfo, "C-02",
	"The first start created the Organization with the defaults of its settings and its outbound address policy.",
	"organization")

// OrganizationUpdated is logged when the Organization's settings changed.
var OrganizationUpdated = newEvent("organization_updated", LevelInfo, "C-20",
	"The Organization's settings changed; fields lists the JSON pointers of the changed fields, and the Audit log "+
		"entry organization.updated has the values before and after (a Secret only as changed).",
	"fields")

// OutboundPolicyUpdated is logged when the outbound address policy changed.
var OutboundPolicyUpdated = newEvent("outbound_policy_updated", LevelInfo, "C-20",
	"The outbound address policy changed: every replica drops its cached policy and closes its idle outbound "+
		"connections at once, so the next request is checked against the new policy. The Audit log entry "+
		"outbound_policy.updated has the values before and after.")

// PartitionsMaintained is logged when partition maintenance created or dropped partitions.
var PartitionsMaintained = newEvent("partitions_maintained", LevelInfo, "C-02",
	"Partition maintenance created the partitions Muster will need (daily for Stored Snapshots and their bodies, "+
		"monthly for Timeline entries, delivery events and the Audit log) or dropped partitions whose whole range is "+
		"older than their retention period; the fields list the partitions by name.",
	"created", "dropped")

// PartitionMaintenanceFailed is logged when partition maintenance failed; it is retried at the next run.
var PartitionMaintenanceFailed = newEvent("partition_maintenance_failed", LevelWarn, "C-02",
	"Partition maintenance failed, for example because a lock was not granted within 2 seconds; the Leader retries "+
		"at the next hourly run. A partition that is still missing when its day or month begins makes writes to its "+
		"table fail.",
	"error")

// LeadershipAcquired is logged when this replica takes the Leader lock and starts the Leader tasks.
var LeadershipAcquired = newEvent("leadership_acquired", LevelInfo, "C-02",
	"This replica took the Leader lock and runs the Leader tasks: partition maintenance, the alive mark, the "+
		"pruning of replica records and the pruning of short-lived state.",
	"replica")

// LeadershipLost is logged when the Leader stops leading because its lock session failed or went silent.
var LeadershipLost = newEvent("leadership_lost", LevelWarn, "C-02",
	"The Leader could not confirm its lock within leader.fencing_timeout, or its lock session failed: it stopped "+
		"every Leader task, closed the lock connection and competes for the lock again.",
	"replica", "error")

// LeaderTaskFailed is logged when a run of a Leader task failed; the task runs again at its next interval.
var LeaderTaskFailed = newEvent("leader_task_failed", LevelWarn, "C-02",
	"A run of a Leader task failed, usually because the database was unavailable; it runs again at its next "+
		"interval.",
	"task", "error")

// DowntimeRecorded is logged when a new Leader finds that no replica was running for longer than
// leader.absence_notice and records the period.
var DowntimeRecorded = newEvent("downtime_recorded", LevelWarn, "C-02",
	"Muster was unavailable: no Leader wrote the alive mark and no replica refreshed its record for the period "+
		"between started_at and ended_at. The new Leader recorded it and opened the recovery window "+
		"(recovery.banner_duration).",
	"started_at", "ended_at", "duration_seconds")

// ReplicasPruned is logged when the Leader removed the records of replicas gone for longer than replica.prune_after.
var ReplicasPruned = newEvent("replicas_pruned", LevelInfo, "C-02",
	"The Leader removed the records of replicas that had not refreshed them for replica.prune_after.",
	"replicas")

// ShortLivedPruned is logged when the short-lived pruning Leader task deleted expired rows from a table.
var ShortLivedPruned = newEvent("short_lived_pruned", LevelInfo, "C-02",
	"The hourly short-lived pruning of the Leader deleted, in batches, rows of a short-lived table that can no "+
		"longer be used, such as sessions that ended or expired auth.session_prune_after ago, sign-in throttles "+
		"without a failure for auth.signin_throttle_prune_after, password setup links that expired "+
		"auth.password_setup_prune_after ago and Account link requests that expired "+
		"account_link.request_prune_after ago; rows is how many it deleted from the table.",
	"table", "rows")

// ClockSkew is logged when this replica's clock differs from the database clock by more than
// process.clock_skew_warning.
var ClockSkew = newEvent("clock_skew", LevelWarn, "C-02",
	"This replica's clock differs from the database clock by more than process.clock_skew_warning; skew_seconds is "+
		"positive when the replica's clock is ahead. Synchronise the clocks with NTP.",
	"skew_seconds", "warning_seconds")

// OutboundBlocked is logged when the outbound address policy refused a request.
var OutboundBlocked = newEvent("outbound_blocked", LevelWarn, "C-02",
	"The outbound address policy refused a request, which fails without retry; rule names the rule and the address "+
		"or proxy it refused. Correct the configured address, or change the policy and its allowed networks.",
	"client", "rule", "scheme", "host")

// OutboundUnverifiedAddress is logged when a request through a proxy was sent with only its host name checked.
var OutboundUnverifiedAddress = newEvent("outbound_unverified_address", LevelInfo, "C-02",
	"A request went through the client's proxy to a host name that Muster cannot resolve itself, so only the name "+
		"was checked against the allowed and denied lists, not its addresses.",
	"client", "scheme", "host")

// AuditEntry is the copy of every Audit log entry on stdout.
var AuditEntry = newEvent("audit_entry", LevelInfo, "C-03",
	"An Audit log entry, as written to audit_log: the actor (its kind, the public_id of the user or Service account, "+
		"or the --actor name of a CLI command), the token used, the Transport, the action <resource>.<verb>, the "+
		"resource, the before/after diff of what was configured (a Secret shows only that it changed) and details.",
	"entry", "at", "actor_kind", "actor", "actor_name", "token_name", "transport", "action", "resource_type",
	"resource", "resource_name", "source_address", "diff", "details")

// BootstrapAdminIgnored is logged at startup when the bootstrap variables are set but the Organization has an Admin.
var BootstrapAdminIgnored = newEvent("bootstrap_admin_ignored", LevelWarn, "C-03",
	"The bootstrap Admin variables are set, but the Organization already has an Admin, so they were ignored and no "+
		"user was created; remove them from the environment.",
	"variables")

// BootstrapAdminMissing is logged at startup when the Organization has no Admin and no bootstrap variables.
var BootstrapAdminMissing = newEvent("bootstrap_admin_missing", LevelWarn, "C-03",
	"The Organization has no Admin and the bootstrap variables are not set, so nobody can sign in to administer "+
		"Muster: set MUSTER_BOOTSTRAP_ADMIN_EMAIL and MUSTER_BOOTSTRAP_ADMIN_PASSWORD (or _FILE) and restart, or run "+
		"muster admin reset-password.")

// PublicURLInsecure is logged at the start of the server when browsers would drop the Secure session cookie on
// MUSTER_PUBLIC_URL: http on a host that is not a loopback host.
var PublicURLInsecure = newEvent("public_url_insecure", LevelWarn, "C-03",
	"MUSTER_PUBLIC_URL is a plain http:// address on a host other than localhost, a name under .localhost, "+
		"127.0.0.0/8 or ::1. The session cookie is Secure, so browsers drop it there and every sign-in returns to the "+
		"sign-in page. Serve Muster over HTTPS through a reverse proxy or an Ingress, or open it through an SSH tunnel "+
		"to localhost (ssh -L 8080:localhost:8080 to the host, then http://localhost:8080), and set MUSTER_PUBLIC_URL "+
		"to that https:// or http://localhost:port address so that the warning stops. host is the host and port of "+
		"MUSTER_PUBLIC_URL.",
	"host")

// APIRequestFailed is logged when an API request fails with an unexpected error and answers 500.
var APIRequestFailed = newEvent("api_request_failed", LevelError, "C-03",
	"An API request failed with an unexpected error, usually because the database was unavailable, and answered "+
		"500 internal; operation is the operationId of the specification.",
	"operation", "error")

// LiveUpdatesListenFailed is logged when a replica loses, or cannot open, the LISTEN connection of the live-update
// hints.
var LiveUpdatesListenFailed = newEvent("live_updates_listen_failed", LevelWarn, "C-03",
	"A replica lost the session connection that listens for live-update hints, or could not open it, usually because "+
		"the database was unavailable; it connects again with a growing delay, up to 30 seconds. Until then the "+
		"browsers connected to it miss the hints of changes and see them at their next read.",
	"error")

// LiveUpdatesListenRestored is logged when a replica listens for live-update hints again after a loss.
var LiveUpdatesListenRestored = newEvent("live_updates_listen_restored", LevelInfo, "C-03",
	"A replica listens for live-update hints again after live_updates_listen_failed; it sent every connected browser "+
		"the hints of everything, so that they read it again.")

// SystemNoticesCheckFailed is logged when a replica cannot read the state of the Organization-wide notices.
var SystemNoticesCheckFailed = newEvent("system_notices_check_failed", LevelWarn, "C-03",
	"A replica could not read the state of the Organization-wide notices, usually because the database was "+
		"unavailable, so the live-updates streams get no hint of a notice that started or ended; logged once until "+
		"a check succeeds again.",
	"error")

// OIDCSignInFailed is logged when an OIDC sign-in or link ends with idp_error: the identity provider or the way to it
// failed, or its answer did not verify.
var OIDCSignInFailed = newEvent("oidc_sign_in_failed", LevelWarn, "C-03",
	"An OIDC sign-in ended at the sign-in page, or the linking of an OIDC identity at the profile page, with "+
		"idp_error: the identity provider reported an error, could not be reached through the back channel or its "+
		"proxy, or answered with an ID token that did not verify. The reason names the step, prefixed with link for a "+
		"link; the error is masked and carries no token or secret.",
	"reason", "error")

// OIDCCheckFailed is logged when a background re-check of an OIDC user could not reach a decision.
var OIDCCheckFailed = newEvent("oidc_check_failed", LevelWarn, "C-03",
	"A background re-check of an OIDC user at the identity provider found it unavailable — unreachable, a timeout, "+
		"408, 429 or 5xx, or the 10-second budget of the refresh spent — or could not run. Nothing changes for the "+
		"user: sessions and Personal access tokens keep working, and the next attempt comes one "+
		"auth.oidc_recheck_interval later, so an incident at the identity provider never signs everybody out. user is "+
		"the public_id of the user, empty when a round of the worker failed; reason names the step; the error is "+
		"masked and carries no token or secret.",
	"user", "reason", "error")

// SnapshotAccepted is logged when the ingestion endpoint stored a webhook body as a Stored Snapshot and answered 202.
var SnapshotAccepted = newEvent("snapshot_accepted", LevelInfo, "C-05",
	"An ingestion request was stored as a pending Stored Snapshot and answered 202: integration and stored_snapshot "+
		"are public_ids, size_bytes the size of the body, route_pattern the route it came by — never the path, which "+
		"may carry the token.",
	"integration", "stored_snapshot", "size_bytes", "route_pattern")

// IngestRejected is logged when the ingestion endpoint refused a request: 401 or 413.
var IngestRejected = newEvent("ingest_rejected", LevelInfo, "C-05",
	"An ingestion or Heartbeat request was refused: outcome unauthorized (401, a missing, wrong or revoked token, an "+
		"API token, or one of a deleted Integration) or too_large (413, a body above ingest.body_limit). integration "+
		"is the public_id of the token's Integration, or unknown; route_pattern is the route it came by — never the "+
		"path, which may carry the token — and client_address the sender. Refused ingestion requests are also "+
		"counted in muster_ingest_requests_total, which the chart rule MusterIngestRejected reports.",
	"integration", "outcome", "route_pattern", "client_address")

// IngestFailed is logged when the ingestion endpoint could not read the token or store the body and answered 500.
var IngestFailed = newEvent("ingest_failed", LevelError, "C-05",
	"An ingestion or Heartbeat request answered 500 because the database could not look up the token, store the "+
		"Stored Snapshot or record the Heartbeat signal, usually because it was unavailable; Alertmanager retries "+
		"an ingestion request, and the next signal replaces a lost one. integration is the public_id of the token's "+
		"Integration, or unknown when the lookup failed; route_pattern is the route it came by.",
	"integration", "route_pattern", "error")

// SnapshotProcessed is logged once for every Stored Snapshot that processing applied, never once per Alert.
var SnapshotProcessed = newEvent("snapshot_processed", LevelInfo, "C-06",
	"A Stored Snapshot was processed: integration and stored_snapshot are public_ids, group_key the Alertmanager "+
		"group it came for, alerts how many Alerts it listed, fired, resolved, gone and continued how many new "+
		"firings, resolutions from Alertmanager or by the deletion of the Integration, Alerts resolved as Gone and "+
		"Continuations it made, dropped the "+
		"resolves of fingerprints that fire nowhere, truncated its truncatedAlerts, routes the public_ids of the "+
		"Routes that took its newly firing Alerts, alert_groups the #N of the Alert Groups it created or changed, "+
		"duration_ms how long processing took, and lane which of the Integration's processing.parallel_groups lanes "+
		"processed it, from 0.",
	"integration", "stored_snapshot", "group_key", "alerts", "fired", "resolved", "gone", "continued", "dropped",
	"truncated", "routes", "alert_groups", "duration_ms", "lane")

// SnapshotFailed is logged when a Stored Snapshot could not be processed and was marked failed.
var SnapshotFailed = newEvent("snapshot_failed", LevelWarn, "C-06",
	"A Stored Snapshot could not be processed and was marked failed with the error: its body is not JSON, lacks the "+
		"fields of an Alertmanager webhook, or processing failed. It is not retried by itself, the Snapshots behind "+
		"it are processed, and muster ingest replay processes it again after a fix. integration and "+
		"stored_snapshot are public_ids.",
	"integration", "stored_snapshot", "error")

// SnapshotProcessingInterrupted is logged when the processing worker could not finish a round or an Integration
// because the database failed; the Stored Snapshot stays pending and is processed again.
var SnapshotProcessingInterrupted = newEvent("snapshot_processing_interrupted", LevelWarn, "C-06",
	"The processing worker stopped a round or an Integration because the database failed or the connection was "+
		"lost; the Stored Snapshots stay pending and are processed at the next attempt, after a growing pause. "+
		"integration is the public_id of the Integration, empty when the round failed.",
	"integration", "error")

// InternalAlertRaised is logged when processing fires an Internal alert of the built-in Integration.
var InternalAlertRaised = newEvent("internal_alert_raised", LevelInfo, "C-06",
	"An Internal alert fired as an Alert of the built-in Muster Integration: alertname names it, fingerprint is the "+
		"Alert's, and entity the public_id of the Integration, Route or Destination it is about, empty when it is "+
		"about none.",
	"alertname", "fingerprint", "entity")

// InternalAlertResolved is logged when processing resolves an Internal alert of the built-in Integration.
var InternalAlertResolved = newEvent("internal_alert_resolved", LevelInfo, "C-06",
	"An Internal alert resolved because its condition cleared or its entity was deleted: alertname names it, "+
		"fingerprint is the Alert's, and entity the public_id of the Integration, Route or Destination it is about, "+
		"empty when it is about none.",
	"alertname", "fingerprint", "entity")

// AlertsStale is logged when the Stale scan resolved Alerts of an Integration as Stale; a scan that resolves nothing
// logs nothing.
var AlertsStale = newEvent("alerts_stale", LevelInfo, "C-06",
	"The Stale scan resolved Alerts of an Integration with a live Heartbeat as Stale, because Alertmanager had not "+
		"listed them for stale_after of live time in any Alertmanager group: integration is the public_id of the "+
		"Integration and count how many Alerts resolved.",
	"integration", "count")

// HeartbeatLive is logged when the Heartbeat of an Integration becomes live: its first signal, or the first after it
// was lost.
var HeartbeatLive = newEvent("heartbeat_live", LevelInfo, "C-07",
	"The Heartbeat of an Integration became live: integration is its public_id, and first is true for the first "+
		"signal after the Heartbeat was turned on and false for a signal that ended a loss, which resolves "+
		"MusterHeartbeatLost.",
	"integration", "first")

// HeartbeatLost is logged when the Leader's Heartbeat check finds that no signal arrived within the timeout.
var HeartbeatLost = newEvent("heartbeat_lost", LevelWarn, "C-07",
	"No Heartbeat signal arrived for an Integration within its Heartbeat timeout, so it is Heartbeat lost and "+
		"MusterHeartbeatLost is raised: integration is its public_id and last_signal_at the time of its last signal.",
	"integration", "last_signal_at")

// GroupKeyPreviewed is logged when a Group key preview was computed.
var GroupKeyPreviewed = newEvent("group_key_previewed", LevelInfo, "C-08",
	"A Group key preview read the Stored Snapshots of a period: route is the public_id of the saved Route it "+
		"previewed, empty for a Route that is not saved yet, period_seconds the period, snapshots_read how many "+
		"distinct bodies it read, truncated whether routing.group_key_preview_max_alerts stopped it with Stored "+
		"Snapshots of the period, or Alerts the Route takes, left unread, and duration_ms how long it took.",
	"route", "period_seconds", "snapshots_read", "truncated", "duration_ms")

// AlertGroupStatusChanged is logged when an Alert Group changed status, by a system transition or a Command.
var AlertGroupStatusChanged = newEvent("alert_group_status_changed", LevelInfo, "C-09",
	"An Alert Group changed status: group is its #N, route the public_id of its Route, from and to the statuses "+
		"(from is empty for a new Alert Group), reason the reason of an automatic change and transport how the "+
		"change reached Muster.",
	"group", "route", "from", "to", "reason", "transport")

// AlertContinued is logged for each Continuation of an Alert that fires in an Alert Group.
var AlertContinued = newEvent("alert_continued", LevelInfo, "C-09",
	"An Alert firing in an Alert Group got a new startsAt without being resolved in between (a Continuation, never "+
		"a new firing): group is the #N of its Alert Group and fingerprint the Alert's.",
	"group", "fingerprint")

// CommandExecuted is logged when a Command ran on an Alert Group.
var CommandExecuted = newEvent("command_executed", LevelInfo, "C-10",
	"A Command ran on an Alert Group: command is its name, group the public_id of the Alert Group, actor the "+
		"public_id of the User or Service account, transport how it reached Muster and outcome done, or unchanged "+
		"for an idempotent repeat such as Acknowledge by the current Owner.",
	"command", "group", "actor", "transport", "outcome")

// CommandRefused is logged when a Command was refused; a refusal writes nothing else.
var CommandRefused = newEvent("command_refused", LevelInfo, "C-10",
	"A Command was refused and changed nothing: command is its name, group the public_id of the Alert Group (empty "+
		"for a bulk command refused as a whole), actor the public_id of the User or Service account, transport how "+
		"it reached Muster and code forbidden for a missing Permission or the code of the command-refused problem.",
	"command", "group", "actor", "transport", "code")

// TimerFailed is logged when a timer worker could not fire a timer; it fires again once its lease runs out.
var TimerFailed = newEvent("timer_failed", LevelWarn, "C-09",
	"A timer could not fire: kind is the timer kind and error what failed. The timer fires again on any replica "+
		"once its lease runs out.",
	"kind", "error")

// TimerFired is logged when an ack timeout notice or a Reminder of an Alert Group fired (C-17.FR-2, FR-4, FR-7).
var TimerFired = newEvent("timer_fired", LevelInfo, "C-17",
	"A timer of an Alert Group fired: kind is ack_timeout or reminder, group the public_id of the Alert Group, "+
		"notice the number of the notice or Reminder it sent, or of the last one a collapse stands for, and missed "+
		"how many overdue ones collapsed into one notices_missed, 0 when none did.",
	"kind", "group", "notice", "missed")

// PresentationBackfillFailed carries no source data or template text.
var PresentationBackfillFailed = newEvent("presentation_backfill_failed", LevelWarn, "C-44",
	"An Alert Group presentation batch failed. A replica retries from the last committed checkpoint.")

// ProfileResultFailed records a retry without the result or Alert data.
var ProfileResultFailed = newEvent("profile_result_failed", LevelWarn, "C-44",
	"A Message profile result could not be applied. The next batch retries the committed result.")

// OpenGroupUpdateDone is logged when a change of configuration reached every open Alert Group of its scope
// (C-26.FR-9).
var OpenGroupUpdateDone = newEvent("open_group_update_done", LevelInfo, "C-26",
	"A change of configuration reached the open Alert Groups of its scope: kind is the kind of the change, such as "+
		"route_minimum_severity; the scope is named by route, destination, team, user, service_account or "+
		"maintenance_window, the public_id of the Route, the Destination, the Team, the User, the Service account or "+
		"the Maintenance window, whichever the kind has, and by none for the Organization; alert_groups is how many "+
		"open Alert Groups it changed.",
	"kind", "route", "destination", "team", "user", "service_account", "maintenance_window", "alert_groups")

// OpenGroupUpdateFailed is logged when a change of configuration could not reach the open Alert Groups of its scope;
// any replica runs it again from where it stopped once its lease runs out (C-26.FR-9).
var OpenGroupUpdateFailed = newEvent("open_group_update_failed", LevelWarn, "C-26",
	"A change of configuration could not reach the open Alert Groups of its scope: kind is the kind of the change, "+
		"route, destination, team, user, service_account or maintenance_window names its scope as in "+
		"open_group_update_done, and error is what failed. Any replica runs it again from the last Alert Group it "+
		"reached once its lease runs out.",
	"kind", "route", "destination", "team", "user", "service_account", "maintenance_window", "error")

// ReminderSkipped is logged when a Reminder came due on an Alert Group that no longer wants it (C-17.FR-4).
var ReminderSkipped = newEvent("reminder_skipped", LevelInfo, "C-17",
	"A Reminder came due and was dropped with its timer: group is the public_id of the Alert Group and reason "+
		"not_acknowledged when it is no longer acknowledged or policy_off when its Route's Reminders are off.",
	"group", "reason")

// AlertGroupsPurged is logged when the Alert Group retention of the Leader deleted details or summary rows.
var AlertGroupsPurged = newEvent("alert_groups_purged", LevelInfo, "C-09",
	"The Alert Group retention of the Leader deleted, in batches, the Alerts inside Alert Groups that ended "+
		"retention.alert_details ago, and the steps of the runs of the Escalation chains and the deliveries of "+
		"Alert Groups resolved then (details, the rows deleted) and the summary rows of Alert Groups resolved "+
		"retention.alert_group_summaries ago, with their Notes (summaries, the Alert Groups deleted).",
	"details", "summaries")

// DeliveryAttempt is logged for every call of the delivery worker to a Destination (C-11.FR-17).
var DeliveryAttempt = newEvent("delivery_attempt", LevelInfo, "C-11",
	"The delivery worker called a Destination: destination is its public_id, group the #N of the Alert Group, empty "+
		"for a Storm summary, kind what it sent (publication, update, thread_reply, storm_summary for any call of a "+
		"Storm summary, final_edit for the last edit of a Root message in a Destination it left, or webhook_event for "+
		"an event of an outgoing webhook in the events mode), outcome delivered or the error class of the answer, code "+
		"the HTTP status of an answer that was not delivered, or the error_code a Telegram answer reports, 0 when it "+
		"was delivered or the outcome carries no status, reason the masked error the messenger answered or the call "+
		"failed with, empty when it was delivered, attempt the number of this attempt, duration_ms how long the call "+
		"took and retry_after_ms the wait a RetryAfter asked for, 0 otherwise.",
	"destination", "group", "kind", "outcome", "code", "reason", "attempt", "duration_ms", "retry_after_ms")

// DeliveryWorkFailed is logged when the delivery worker could not attempt a delivery, a Thread reply or an event of
// an outgoing webhook, probe a Broken Destination or settle a Page.
var DeliveryWorkFailed = newEvent("delivery_work_failed", LevelWarn, "C-11",
	"The delivery worker could not attempt a delivery, a Thread reply or an event of an outgoing webhook in the "+
		"events mode, or probe a Broken Destination (work is delivery, thread_reply, webhook_event or probe), or "+
		"mark the first Publication of an Alert Group once its outcome committed (work is mark_published), or "+
		"settle the outcome of a Page once its Thread replies ended (work is page), because of error, such as a "+
		"lost database connection. Any replica attempts it again once its lease runs out, or at the next probe; a "+
		"first Publication is marked again by the next delivered call or event of the Alert Group, and a Page is "+
		"settled again by the next round of the delivery worker.",
	"work", "error")

// DestinationBroken is logged when a Destination becomes Broken (C-11.FR-9).
var DestinationBroken = newEvent("destination_broken", LevelWarn, "C-11",
	"A Destination became Broken: destination is its public_id, cause fatal after a Fatal error or unavailable after "+
		"the Transient budget ran out, and reason the masked error the messenger answered. Its deliveries wait, "+
		"MusterDestinationBroken fires and a probe runs every delivery.broken_probe_interval.",
	"destination", "cause", "reason")

// DestinationRecovered is logged when a Broken Destination becomes healthy again (C-11.FR-9, FR-19).
var DestinationRecovered = newEvent("destination_recovered", LevelInfo, "C-11",
	"A Broken Destination is healthy again after a successful probe or Destination check: destination is its "+
		"public_id and broken_for_s how long it was Broken, in seconds. Its deliveries resume with the current state.",
	"destination", "broken_for_s")

// DeliveryPossibleDuplicate is logged when a Publication starts again after an earlier start that was never recorded
// (C-11.FR-12), or, for a bridge, when such a retry was not replayed (C-22.FR-6).
var DeliveryPossibleDuplicate = newEvent("delivery_possible_duplicate", LevelWarn, "C-11",
	"A Publication started again after an earlier start whose outcome was never recorded, such as after a crash, "+
		"or, for a bridge, after a request that got no answer, and the bridge did not replay it: destination is the "+
		"public_id of the Destination and group the public_id of the Alert Group. The messenger may show the Root "+
		"message twice.",
	"destination", "group")

// DeliveryNotDelivered is logged when a delivery or a Thread reply ends as Not delivered (C-11.FR-10).
var DeliveryNotDelivered = newEvent("delivery_not_delivered", LevelWarn, "C-11",
	"A delivery ended as Not delivered after an answer the adapter could not classify, because no adapter serves "+
		"the Destination type, or because the Connection of its deleted Destination was deleted: destination is the "+
		"public_id of the Destination, group the public_id of the Alert Group, empty for a Storm summary, kind what "+
		"was sent (publication, update, thread_reply, storm_summary or final_edit) and error_class unknown. The next "+
		"change of the Alert Group starts a new delivery.",
	"destination", "group", "kind", "error_class")

// WebhookEventNotDelivered is logged when an event of an outgoing webhook ends as Not delivered (C-15.FR-6).
var WebhookEventNotDelivered = newEvent("webhook_event_not_delivered", LevelWarn, "C-15",
	"An event of an outgoing webhook in the events mode ended as Not delivered after an answer that is not retried "+
		"and does not make the Destination Broken — 400, 413, 422, a redirect, which is never followed, or another "+
		"unknown answer — or because its request template failed: destination is the public_id of the Destination, "+
		"group the public_id of the Alert Group, lifecycle_event the lifecycle event and status the HTTP status of "+
		"the answer, empty without one. The next event of the Alert Group follows.",
	"destination", "group", "lifecycle_event", "status")

// WebhookTemplateFailed is logged when a request template of an outgoing webhook failed, so the request was not sent
// (C-15.FR-7, ADR-0012).
var WebhookTemplateFailed = newEvent("webhook_template_failed", LevelWarn, "C-15",
	"A request template of an outgoing webhook failed, so that request was not sent and its delivery, Thread reply or "+
		"event ended as Not delivered with no fallback body: destination is the public_id of the Destination, group "+
		"the public_id of the Alert Group, empty for a Storm summary, request the request — create, update, "+
		"open_thread, reply_in_thread or events — and error what failed, with its line and column and every Secret "+
		"masked. The Destination shows a template error and MusterTemplateError fires until one of its requests "+
		"renders again. Logged once the outcome is recorded.",
	"destination", "group", "request", "error")

// WebhookValueMissing is logged when an extraction rule of an outgoing webhook found nothing in a response
// (C-15.FR-4).
var WebhookValueMissing = newEvent("webhook_value_missing", LevelWarn, "C-15",
	"An extraction rule of the \"create\" or \"open thread\" request of an outgoing webhook found nothing in the "+
		"response: destination is the public_id of the Destination, group the public_id of the Alert Group and rule "+
		"the name of the rule. The request counts as delivered and the Timeline records template_value_missing; a "+
		"later request that reads the value fails as a template error. Logged once the outcome is recorded.",
	"destination", "group", "rule")

// DestinationTested is logged after each Destination test (C-16.FR-5).
var DestinationTested = newEvent("destination_tested", LevelInfo, "C-16",
	"A person tested a Destination: destination is its public_id and steps each step of the test with its error "+
		"class, as name:class separated by commas, such as message:none,press:none; the class none is a step that "+
		"succeeded, limited one that found no limiter token in time and sent nothing. The Audit log entry "+
		"destination.tested records the same with the source.",
	"destination", "steps")

// DestinationTestRunStarted is logged when a step-by-step test of a Destination starts (C-42.FR-1).
var DestinationTestRunStarted = newEvent("destination_test_run_started", LevelInfo, "C-42",
	"A person or a Service account started a step-by-step test of a Destination: destination is its public_id, run "+
		"the public_id of the run (DT…), source the kind of its source, alert_group or example, and severity_level "+
		"the Severity level of its Test message. Its first step follows at once.",
	"destination", "run", "source", "severity_level")

// DestinationTestStepMade is logged after each step made or tried of a step-by-step test (C-42.FR-2, FR-3).
var DestinationTestStepMade = newEvent("destination_test_step_made", LevelInfo, "C-42",
	"A step of a step-by-step test of a Destination was made or tried: destination and run name the Destination and "+
		"the run, step is the step, such as acknowledge, and requests each request of the step with its error class, "+
		"as name:class separated by commas, such as update:none,reply_in_thread:none; a step with a class other than "+
		"none failed and is made again by the next call, and one limited sent nothing.",
	"destination", "run", "step", "requests")

// DestinationTestRunEnded is logged when a step-by-step test ends (C-42.FR-1).
var DestinationTestRunEnded = newEvent("destination_test_run_ended", LevelInfo, "C-42",
	"A step-by-step test of a Destination ended: destination and run name the Destination and the run, and reason "+
		"says why — completed, its last step was made; ended, a person ended it; expired, it made no step for "+
		"destination_test.idle_timeout. Its Test messages stay in the Destination.",
	"destination", "run", "reason")

// DestinationTestPress is logged when a press on a Test message of a step-by-step test is recorded on its run
// (C-42.FR-5).
var DestinationTestPress = newEvent("destination_test_press", LevelInfo, "C-42",
	"A press on a button of a Test message of a step-by-step test, or a Text command in the Thread of a Bridge run's "+
		"Test message, reached Muster and was recorded on its run, which getDestinationTestRun lists: destination and "+
		"run name the Destination and the run, step the step whose message was pressed, and action the Command of the "+
		"button or of the Text command. It changed nothing and was answered that it is a test message; the line of "+
		"the messenger's press names the account as it does for any press. The bot's own press of a Mattermost run's "+
		"first step is logged after that step.",
	"destination", "run", "step", "action")

// MattermostPress is logged for each request to the callback of Mattermost button presses (C-13.FR-4).
var MattermostPress = newEvent("mattermost_press", LevelInfo, "C-13",
	"The callback of a Mattermost Connection received a button press and answered 200 with a JSON object, never "+
		"with update: connection is the public_id of the Connection, empty when it does not exist; group the "+
		"public_id of the Alert Group and command the Command, once the signed action id is verified; outcome done or "+
		"unchanged for a Command that ran; refused, forbidden, not_linked, disabled or not_verified for a press that "+
		"changed nothing, answered only after the post was matched. direct_message is the public_id of a direct "+
		"message, empty for other presses. other_user is a press by someone else. expired for a press on a Reminder "+
		"whose button was signed by a key that is no longer in the Keyring, answered that the button has expired; "+
		"test for a press of a test message "+
		"by a person, answered that nothing changed, and test_press for the bot's own press of it during a "+
		"Destination test, answered with nothing; invalid_request for a body that is not a press, unknown_connection, "+
		"or failed, answered once the press is bound to its post; answer how the person was answered: ephemeral_post "+
		"for an ephemeral post in the channel, or in the Thread of the Root message for a press on a Reminder, "+
		"ephemeral_text for the text in the callback's answer, shown in the "+
		"Thread, when that post was not made, absent when nothing was answered; error why the press failed or why "+
		"its ephemeral post was not sent, masked of secrets, never the 403 of a bot without the permission to make "+
		"ephemeral posts.",
	"connection", "group", "direct_message", "command", "outcome", "answer", "error")

// TelegramPress is logged for each button press of a Telegram Connection that was not dropped (C-14.FR-4, FR-5).
var TelegramPress = newEvent("telegram_press", LevelInfo, "C-14",
	"A callback_query of a Telegram Connection — a button press — was handled and answered with answerCallbackQuery "+
		"before the Root message was edited: connection is the public_id of the Connection; group the public_id of "+
		"the Alert Group and command the Command, once the button data is verified; outcome done or unchanged for a "+
		"Command that ran; refused, forbidden, not_linked, disabled or not_verified for a press that changed nothing; "+
		"direct_message is the public_id of a private Page message, empty otherwise. other_user means another User pressed it. "+
		"expired for a press on a Reminder whose button was signed by a key that is no longer in the Keyring, "+
		"answered that the button has expired; test for a press of a test message, answered that nothing changed; "+
		"failed when a read or the Command failed. error, when present, says why the press failed or why its answer "+
		"was not made — no limiter token within the interactive budget, or Telegram refusing an answer that came too "+
		"late — masked of the bot token. The update is confirmed whatever the outcome, so that a press never runs "+
		"twice.",
	"connection", "group", "command", "outcome", "direct_message", "error")

// TelegramPressDropped is logged when a Telegram button press was dropped as too old (C-14.FR-4, AC-4).
var TelegramPressDropped = newEvent("telegram_press_dropped", LevelInfo, "C-14",
	"A button press of a Telegram Connection arrived after the Connection had received no updates for longer than "+
		"telegram.press_max_age — no successful long poll, or Muster not running — and was dropped without an answer: "+
		"Telegram kept it during the gap, and acting on it now could undo what people did since. connection is the "+
		"public_id of the Connection, gap_seconds the gap before the update that carried the press. Nothing changed; "+
		"the person can press again.",
	"connection", "gap_seconds")

// TelegramPollConflict is logged when getUpdates of a Telegram Connection was refused with 409 (C-14.FR-1, F-018).
var TelegramPollConflict = newEvent("telegram_poll_conflict", LevelInfo, "C-14",
	"The long poll of a Telegram Connection was refused with 409 Conflict: another process polls the same bot, or a "+
		"webhook is set for it. The poller waits backoff_ms, with jitter, and polls again; it is not a delivery "+
		"outcome and makes nothing Broken. connection is the public_id of the Connection. Lines that keep coming mean "+
		"that a second installation polls the bot, or that its webhook was set elsewhere: the connection check shows it.",
	"connection", "backoff_ms")

// TelegramPollFailed is logged when a long poll of a Telegram Connection failed other than with 409 (C-14.FR-1).
var TelegramPollFailed = newEvent("telegram_poll_failed", LevelWarn, "C-14",
	"A long poll of a Telegram Connection failed after the retries of the background client class, or an update it "+
		"brought could not be handed to the router: connection is the public_id of the Connection, error what failed, "+
		"with the bot token and the path prefix of the base URL masked. The poller backs off and polls again from the "+
		"stored offset.",
	"connection", "error")

// TelegramUpdateDropped is logged when an update of a Telegram Connection has no handler (C-14.FR-1, FR-8).
var TelegramUpdateDropped = newEvent("telegram_update_dropped", LevelInfo, "C-14",
	"An update of a Telegram Connection reached the update router, which has no handler for its kind and drops it: "+
		"connection is the public_id of the Connection, kind one of callback_query, chat_message, private_message, "+
		"my_chat_member or other. Private messages, such as /start, go to the handler of Account links.",
	"connection", "kind")

// AccountLinkLinked is logged when a messenger account was linked to a User (C-18.FR-2, FR-3, C-22.FR-15,
// C-24.FR-12).
var AccountLinkLinked = newEvent("account_link_linked", LevelInfo, "C-18",
	"A messenger account was linked to a User, through /start with a deep-link token in Telegram, a code from the "+
		"bot's direct message in Mattermost or Slack, or through a Bridge an account_link event with a token sent to "+
		"the bot or a code from the bot's direct message, and the account-links hint went to the User: messenger is "+
		"telegram, mattermost, bridge or slack, connection the public_id of the Connection, user the public_id of the "+
		"User. error, when present, says why the bot's confirmation or the answer to the account_link event was not "+
		"sent; the link stays. Never carries the token or the code.",
	"messenger", "connection", "user", "error")

// AccountLinkRejected is logged when a link of a messenger account was refused (C-18.FR-2, FR-3, FR-5,
// C-22.FR-15, C-24.FR-12).
var AccountLinkRejected = newEvent("account_link_rejected", LevelInfo, "C-18",
	"A link of a messenger account was refused and recorded as account_link.link_rejected: messenger is telegram, "+
		"mattermost, bridge or slack, connection the public_id of the Connection, reason token_unknown, token_used, "+
		"token_expired or wrong_connection for a /start or a Bridge account_link event, wrong_code, token_used or "+
		"token_expired for a Mattermost, Bridge or Slack code, or conflict for an account linked to another User. "+
		"error, when present, says why the bot's answer was not sent. Never carries the token or the code.",
	"messenger", "connection", "reason", "error")

// AccountLinkCodeWithheld is logged when the code of a link request was withheld (C-18.FR-3, C-22.FR-15,
// C-24.FR-12).
var AccountLinkCodeWithheld = newEvent("account_link_code_withheld", LevelInfo, "C-18",
	"A User asked for a link code to a Mattermost, Bridge or Slack account that had received the codes "+
		"account_link.mattermost_code_requests, account_link.bridge_code_requests or account_link.slack_code_requests "+
		"allow within the hour across Users, so that nothing was sent and the request was answered as if it had been: "+
		"messenger is mattermost, bridge or slack, connection the public_id of the Connection, user the public_id of "+
		"the requesting User. Never carries the account, the handle or the code.",
	"messenger", "connection", "user")

// AccountLinkUnlinked is logged when an Account link was removed (C-18.FR-4, FR-6, C-03.FR-13).
var AccountLinkUnlinked = newEvent("account_link_unlinked", LevelInfo, "C-18",
	"An Account link was removed and recorded as account_link.unlink: messenger is telegram, mattermost, bridge or "+
		"slack, connection the public_id of the Connection it was made through, user the public_id of its User, "+
		"reason removed when the User or an Admin unlinked it, replaced when a new link of the User in the same "+
		"identity space took its place, or user_deleted when its User was deleted.",
	"messenger", "connection", "user", "reason")

// TelegramUpdateFailed is logged when the webhook endpoint of a Telegram Connection answered 500 (C-14.FR-1).
var TelegramUpdateFailed = newEvent("telegram_update_failed", LevelWarn, "C-14",
	"The webhook endpoint of a Telegram Connection could not look up the Connection or hand the update to the "+
		"router, usually because the database was unavailable, and answered 500; Telegram sends the update again. "+
		"connection is the public_id from the path, error what failed.",
	"connection", "error")

// TelegramWebhookSet is logged when Muster set the webhook of a Telegram Connection (C-14.FR-1).
var TelegramWebhookSet = newEvent("telegram_webhook_set", LevelInfo, "C-14",
	"A Telegram Connection was saved in the webhook update mode and setWebhook set its webhook, with a new secret "+
		"token, at MUSTER_INGEST_URL: connection is the public_id of the Connection, host the host of the webhook's URL.",
	"connection", "host")

// TelegramWebhookDeleted is logged when Muster removed the webhook of a deleted Telegram Connection (C-14.FR-1).
var TelegramWebhookDeleted = newEvent("telegram_webhook_deleted", LevelInfo, "C-14",
	"A Telegram Connection in the webhook update mode was deleted and deleteWebhook, called with its bot and base URL "+
		"after the deletion, removed its webhook: connection is the public_id of the Connection.",
	"connection")

// TelegramWebhookDeleteFailed is logged when Muster could not remove the webhook of a deleted Telegram Connection
// (C-14.FR-1).
var TelegramWebhookDeleteFailed = newEvent("telegram_webhook_delete_failed", LevelWarn, "C-14",
	"A Telegram Connection in the webhook update mode was deleted, and deleteWebhook, called with its bot and base URL "+
		"as a best effort after the deletion, failed: connection is the public_id of the Connection, error what "+
		"Telegram or the network answered, without the bot token. The deletion stands; Telegram keeps posting the "+
		"bot's updates to Muster, which answers them 401, until the webhook is removed with the bot's token elsewhere.",
	"connection", "error")

// BridgeInfoRead is logged when Muster read the info of a Bridge Connection (C-22.FR-2, FR-24).
var BridgeInfoRead = newEvent("bridge_info_read", LevelInfo, "C-22",
	"Muster read the info of a Bridge Connection, on a Connection check, when the Connection was created or saved "+
		"with a new base URL or token, or because its copy was older than bridge.info_max_age: connection is the "+
		"public_id of the Connection, protocol_version the version the bridge speaks, features the names of the "+
		"optional features it declares.",
	"connection", "protocol_version", "features")

// BridgeInfoReadFailed is logged when the read of the info of a Bridge Connection right after its save failed
// (C-22.FR-2).
var BridgeInfoReadFailed = newEvent("bridge_info_read_failed", LevelWarn, "C-22",
	"Muster could not read the info of a Bridge Connection right after it was created or saved with a new base URL "+
		"or token, and the save stands: connection is the public_id of the Connection and error what failed — the "+
		"check code of the step info with the bridge's text, masked of the token and the push secret, no limiter "+
		"token within delivery.interactive_budget, or a failed store of the info. The Connection has no info until "+
		"its check, or a call that depends on it, reads it; until then a Page through its Destinations names "+
		"people without markers. Check the Connection from its page; its Request log has the request.",
	"connection", "error")

// BridgeRepublishedPastEditWindow is logged when a Bridge Root message past its edit window was published again
// (C-22.FR-9, FR-24).
var BridgeRepublishedPastEditWindow = newEvent("bridge_republished_past_edit_window", LevelInfo, "C-22",
	"The status of an Alert Group changed while its Bridge Root message was past the bridge's edit window, so Muster "+
		"posted a new Root message Quietly and replied under the old one with a link to it: destination is the "+
		"public_id of the Destination, group the public_id of the Alert Group, old_message_id and new_message_id the "+
		"bridge's ids of the old and the new Root message. Later Thread replies go under the new one; the old one keeps "+
		"working. Logged once the republication was recorded.",
	"destination", "group", "old_message_id", "new_message_id")

// BridgePress is logged for each press event of a Bridge Connection that was not dropped (C-22.FR-12, FR-13, FR-24).
var BridgePress = newEvent("bridge_press", LevelInfo, "C-22",
	"A press event of a Bridge Connection — a button press the bridge had already confirmed to its messenger — was "+
		"handled, once its id was recorded: connection is the public_id of the Connection, external_id the "+
		"messenger account that pressed, empty for a direct message. direct_message is its public_id, empty otherwise. An outcome of other_user means a different person pressed. group the public_id of the Alert Group and command the Command, once the "+
		"button data is verified against the pressed message; outcome done or unchanged for a Command that ran, "+
		"which is not answered; refused, forbidden, not_linked, disabled or not_verified for a press that changed "+
		"nothing; expired for a press on a Reminder whose button was signed by a key that is no longer in the "+
		"Keyring; test for a press of a test message; unknown_message for a press on a message Muster did not post "+
		"through the Connection, which is not answered; failed when the Command failed. Every outcome but done, "+
		"unchanged and unknown_message is answered through answerEvent; error, when present, says why the press "+
		"failed or why its answer was not made — no limiter token within the interactive budget, or the bridge "+
		"refusing it — masked of the token. An answer that failed is not sent again.",
	"connection", "group", "command", "outcome", "external_id", "direct_message", "error")

// BridgePressDropped is logged when a press event of a Bridge Connection was dropped as too old (C-22.FR-12).
var BridgePressDropped = newEvent("bridge_press_dropped", LevelInfo, "C-22",
	"A press event of a Bridge Connection arrived more than bridge.event_max_age after its occurred_at, by Muster's "+
		"real clock, and was dropped without an answer: acting on it now could undo what people did since. "+
		"connection is the public_id of the Connection, external_id the messenger account that pressed and "+
		"age_seconds how old the press was. Nothing changed; the person can press again.",
	"connection", "external_id", "age_seconds")

// BridgeAcknowledgementDropped is logged when a notification_acknowledged event of a Notification gateway was too old
// to act on (C-22.FR-11, C-30.FR-6).
var BridgeAcknowledgementDropped = newEvent("bridge_acknowledgement_dropped", LevelInfo, "C-30",
	"A notification_acknowledged event of a Bridge Connection arrived more than bridge.event_max_age after its "+
		"occurred_at, by Muster's real clock — such as one a gateway sent again after bridge.event_dedup_window — and "+
		"was dropped without an answer, so that it never makes the person an Owner again: connection is the "+
		"public_id of the Connection, event_id the event's id and age_seconds how old it was. Nothing changed.",
	"connection", "event_id", "age_seconds")

// BridgeTextCommand is logged for each Text command in a Thread of a Bridge Connection (C-22.FR-14, FR-24).
var BridgeTextCommand = newEvent("bridge_text_command", LevelInfo, "C-22",
	"A thread_message event of a Bridge Connection was a Text command — one of the words of bridge.text_commands — "+
		"and was handled once its id was recorded: connection is the public_id of the Connection, external_id the "+
		"messenger account that wrote it, group the public_id of the Alert Group of the message whose Thread it is "+
		"in, command the Command; outcome done or unchanged for a Command that ran, answered \"Done: {command} #N\"; "+
		"refused, forbidden, not_linked, disabled or unknown_duration — a Snooze duration or preset the Route does not "+
		"offer — for a Text command that changed nothing; test for one in the Thread of the Test message of a "+
		"step-by-step test going on, which changed nothing and is answered that it is a test message; "+
		"unknown_message for one in the Thread of any other message Muster did not post through the Connection, "+
		"which is not answered; dropped for one older than "+
		"bridge.event_max_age, which is not answered; failed when the Command failed. error, when present, says "+
		"why the Command failed or why its answer was not made, masked of the token. Any other text in a Thread is "+
		"neither answered nor logged.",
	"connection", "group", "command", "outcome", "external_id", "error")

// BridgeEventRejected is logged when Muster refused a pushed Bridge event, or skipped a polled one that is no event
// (C-22.FR-11, FR-24).
var BridgeEventRejected = newEvent("bridge_event_rejected", LevelInfo, "C-22",
	"A Bridge event was refused and changed nothing: connection is the public_id the request named, empty when it is "+
		"not a well-formed public_id, and reason why — unknown_connection (no Bridge Connection with this id, or a "+
		"deleted one), poll_mode (the Connection receives its events by polling), signature (a webhook header is "+
		"missing or no signature matches the push secret), timestamp (webhook-timestamp is further than "+
		"bridge.push_tolerance from Muster's real clock), each answered 401; not_an_event (the body is no event of "+
		"the Bridge protocol), id_mismatch (the event's id is not webhook-id) or too_large, each answered 400. A "+
		"polled event that is no event is skipped with not_an_event, and the batch goes on. Never carries the "+
		"signature, the push secret, the headers or the body.",
	"connection", "reason")

// BridgeEventUnhandled is logged when a Bridge event of a type this binary reads found no handler (C-22.FR-11).
var BridgeEventUnhandled = newEvent("bridge_event_unhandled", LevelInfo, "C-22",
	"A Bridge event of a type that this Muster reads but no handler of this process takes — notification_acknowledged "+
		"in a process without the Acknowledge through a Notification gateway, which a running server always has — "+
		"was recorded as handled without acting on it, and acknowledged: connection is the public_id of the "+
		"Connection, event_id the event's id and type its type. The event is not handled again.",
	"connection", "event_id", "type")

// DemoCheckFailed is logged when the check of a demo Connection at the start of `muster dev` failed (C-30.FR-1).
var DemoCheckFailed = newEvent("demo_check_failed", LevelWarn, "C-01",
	"The check that `muster dev` runs at start on a demo Connection, the Notification gateway \"Example Gateway\", "+
		"failed or could not run, and the start went on: connection is the public_id of the Connection and error "+
		"what failed — a step with its code and message, or why the check did not run. Its roles stay those of its "+
		"last stored info until a check passes; check it again from its page or the API.",
	"connection", "error")

// GatewayNotificationSent is logged for each sendNotification through a Notification gateway (C-30.FR-10).
var GatewayNotificationSent = newEvent("gateway_notification_sent", LevelInfo, "C-30",
	"Muster called sendNotification of a Bridge Connection in the role gateway: connection is the public_id of the "+
		"Connection, key the Idempotency-Key of the call, which its retries reuse, and class how the bridge answered "+
		"it — ok, or the error class of the Bridge protocol: transient, rate_limited, gone, forbidden or invalid. "+
		"The contact and the text are never logged; the Request log of the Connection has the request.",
	"connection", "key", "class")

// GatewayContactCodeSent is logged for each code of a contact at a Notification gateway that Muster sent or tried to
// send (C-30.FR-3).
var GatewayContactCodeSent = newEvent("gateway_contact_code_sent", LevelInfo, "C-30",
	"A person asked for the confirmation code of their contact at a Notification gateway: user is the public_id of "+
		"the User, connection the public_id of the gateway's Connection, contact the public_id of the contact, and "+
		"outcome ok when the gateway accepted the notification, limited when no limiter token was free within "+
		"delivery.interactive_budget and nothing was sent, the error class of the Bridge protocol — transient, "+
		"rate_limited, gone, forbidden or invalid — when the gateway refused it, error when it failed otherwise, or "+
		"withheld when the contact text had received the codes gateway.contact_code_requests allows within the hour "+
		"across Users, so that nothing was sent and the request was answered as if it had been. The contact text and "+
		"the code are never logged.",
	"user", "connection", "contact", "outcome")

// DirectMessageQueued and DirectMessageDropped name only public ids, never a person's messenger account.
var DirectMessageQueued = newEvent("direct_message_queued", LevelInfo, "C-43",
	"A Page queued a direct message. The public ids identify the direct message, Connection and Alert Group.",
	"public_id", "connection", "group")

var DirectMessageDropped = newEvent("direct_message_dropped", LevelInfo, "C-43",
	"The rule or chain stopped before the Page's direct message was sent.",
	"public_id", "connection", "group")

var AccountLinkUnreachable = newEvent("account_link_unreachable", LevelWarn, "C-43",
	"A Page marked an Account link unreachable by direct message. Muster still tries the next Page.",
	"messenger", "connection", "reason")

var DirectMessageSent = newEvent("direct_message_sent", LevelInfo, "C-43",
	"The messenger accepted a Page by direct message.", "public_id", "connection", "group")

var DirectMessageNotDelivered = newEvent("direct_message_not_delivered", LevelWarn, "C-43",
	"A Page by direct message ended Not delivered with its reason.", "public_id", "connection", "group", "reason")

var DirectMessageAttemptFailed = newEvent("direct_message_attempt_failed", LevelWarn, "C-43",
	"A direct message will be retried. The error class identifies a Transient answer, RetryAfter or rejected "+
		"markup before the plain text retry of a send or edit.",
	"public_id", "connection", "group", "error_class")

var DirectMessageEdited = newEvent("direct_message_edited", LevelInfo, "C-43",
	"The messenger accepted the single edit of a Page by direct message.", "public_id", "connection", "group")

var DirectMessageEditFailed = newEvent("direct_message_edit_failed", LevelWarn, "C-43",
	"The edit of a direct message failed. The Page stays delivered.", "public_id", "connection", "group", "error_class")

// GatewayCallQueued is logged for each Page queued as a call through a Notification gateway (C-30.FR-4, FR-10).
var GatewayCallQueued = newEvent("gateway_call_queued", LevelInfo, "C-30",
	"A Page through a Notification gateway joined the call that waits for its first attempt, or started one: call is "+
		"the public_id of the call, connection of the gateway's Connection, user of the User called, group the #N of "+
		"the Alert Group, joined true when the call was waiting already, and not_before when it may go, empty while "+
		"the previous call to the person through that gateway is still being sent. Never carries the contact or the "+
		"text of the call.",
	"call", "connection", "user", "group", "joined", "not_before")

// GatewayCallAttempted is logged for each attempt of a call through a Notification gateway that ended (C-30.FR-10).
var GatewayCallAttempted = newEvent("gateway_call_attempted", LevelInfo, "C-30",
	"An attempt of a call through a Notification gateway ended: call is the public_id of the call, connection of the "+
		"gateway's Connection, attempt its number, and outcome accepted — a replayed answer to its Idempotency-Key "+
		"included, with replayed true — or the error class of the answer, retry_after, transient, fatal or unknown, "+
		"as muster_gateway_calls_total counts it. Never carries the contact or the text of the call.",
	"call", "connection", "attempt", "outcome", "replayed")

// GatewayCallNotDelivered is logged when a call through a Notification gateway ended Not delivered (C-30.FR-7).
var GatewayCallNotDelivered = newEvent("gateway_call_not_delivered", LevelWarn, "C-30",
	"A call through a Notification gateway ended Not delivered and recorded page_not_delivered on its Alert Groups: "+
		"call is the public_id of the call, connection of the gateway's Connection, user of the User called, reason "+
		"call_refused when the gateway refused it, call_unknown for an answer Muster cannot classify, "+
		"call_budget_used once delivery.transient_budget was used, by failed attempts or by the time of waits the "+
		"gateway asked for, no_confirmed_contact when the person had no confirmed contact at the gateway, or "+
		"gateway_deleted when the gateway was deleted, or is no Notification gateway any more, before the call went, "+
		"or when Muster refused the call at its attempt for that reason without reaching the gateway, or "+
		"gateway_broken when the call came due while the gateway was Broken, and error the gateway's answer, "+
		"masked. Never carries the contact or the text of the call.",
	"call", "connection", "user", "reason", "error")

// GatewayCallDropped is logged when a call through a Notification gateway ended without being sent again because the
// Paging stopped on every Alert Group it is about (C-30.FR-4).
var GatewayCallDropped = newEvent("gateway_call_dropped", LevelInfo, "C-30",
	"A call through a Notification gateway ended dropped: every Alert Group it is about had stopped — acknowledged, "+
		"snoozed or resolved — before its first attempt, so it was never sent, or while it was being retried, so its "+
		"retries ended. call is the public_id of the call, connection of the gateway's Connection, and attempts how "+
		"many attempts it made.",
	"call", "connection", "attempts")

// GatewayCallFailed is logged when the gateway sender could not attempt a call or record its outcome (C-30.FR-4).
var GatewayCallFailed = newEvent("gateway_call_failed", LevelWarn, "C-30",
	"The gateway sender could not attempt a call through a Notification gateway, or record how its attempt ended, "+
		"because of error, such as a lost database connection: call is the public_id of the call. Any replica "+
		"attempts it again once its lease runs out, with the same Idempotency-Key, so that a gateway that already "+
		"accepted it answers replayed. Never carries the contact or the text of the call.",
	"call", "error")

// GatewayAcknowledgeRefused is logged when a notification_acknowledged event of a Notification gateway acknowledged
// nothing because of its action data, the call it names or the person the call was for (C-30.FR-6).
var GatewayAcknowledgeRefused = newEvent("gateway_acknowledge_refused", LevelInfo, "C-30",
	"A notification_acknowledged event of a Notification gateway ran no Command, and was answered so: call is the "+
		"public_id of the call its action data names, empty when the data names none, connection the public_id of the "+
		"Connection that reported it, and reason not_verified for data that is not Muster's signature of a call, "+
		"expired for data signed with a key that left the Keyring, unknown_call for a call that is not one of this "+
		"Connection, not_accepted for a call the gateway never accepted, notification_mismatch for an event whose "+
		"notification_id is not the one the gateway accepted the call under, stale_call for a call that ended more "+
		"than twice bridge.event_max_age ago by the business clock, disabled or deleted for a person the call was for "+
		"who is disabled or deleted. Refusals of the Commands themselves are logged as command_refused.",
	"call", "connection", "reason")

// GatewayBroken is logged when a Notification gateway becomes Broken (C-30.FR-8).
var GatewayBroken = newEvent("gateway_broken", LevelWarn, "C-30",
	"A Notification gateway became Broken: connection is the public_id of its Connection, cause fatal after a call "+
		"it answered with a Fatal error, such as a refused token, or unavailable after a call used up "+
		"delivery.transient_budget, and reason the masked error it answered. Calls that come due while it is Broken "+
		"end Not delivered with gateway_broken and are never sent after it recovers; MusterNotificationGatewayBroken "+
		"fires and a probe through info runs every delivery.broken_probe_interval. The Destinations of the same "+
		"bridge are not affected.",
	"connection", "cause", "reason")

// GatewayProbeFailed is logged when the outcome of a probe of a Broken Notification gateway could not be recorded
// (C-30.FR-8).
var GatewayProbeFailed = newEvent("gateway_probe_failed", LevelWarn, "C-30",
	"The outcome of a probe of a Broken Notification gateway through info could not be recorded because of error, "+
		"such as a lost database connection: connection is the public_id of its Connection. The gateway stays Broken "+
		"and is probed again after delivery.broken_probe_interval, by any replica.",
	"connection", "error")

// GatewayRecovered is logged when a Broken Notification gateway is in order again (C-30.FR-8).
var GatewayRecovered = newEvent("gateway_recovered", LevelInfo, "C-30",
	"A Broken Notification gateway is in order again after a successful probe through info or a successful check "+
		"of its Connection: connection is the public_id of its Connection, by probe or check, and broken_for_s how "+
		"long it was Broken, in seconds. MusterNotificationGatewayBroken resolves; the calls that came due meanwhile "+
		"are not sent.",
	"connection", "by", "broken_for_s")

// GatewayContactCodeRejected is logged when a code typed for a contact at a Notification gateway did not confirm it
// (C-30.FR-3).
var GatewayContactCodeRejected = newEvent("gateway_contact_code_rejected", LevelWarn, "C-30",
	"A code typed for a contact at a Notification gateway was refused: user is the public_id of the User, "+
		"connection the public_id of the gateway's Connection, contact the public_id of the contact, and reason "+
		"wrong_code, other_session for a code asked for in another web session, which counts as an attempt like a "+
		"wrong one, used, void — after the last wrong attempt, a newer code or a failed sending — expired or "+
		"no_code; attempts_remaining is how many codes the contact still takes. The contact text and the code are "+
		"never logged.",
	"user", "connection", "contact", "reason", "attempts_remaining")

// BridgeEventFailed is logged when the handling of a Bridge event failed and its id was not recorded
// (C-22.FR-11, FR-24).
var BridgeEventFailed = newEvent("bridge_event_failed", LevelWarn, "C-22",
	"The handling of a Bridge event failed — the read of a pushed event's Connection or of its secrets, its "+
		"claim, the read of the message it names or of the Account link, or the deleted Root message flow — so its "+
		"id was not recorded as handled: connection is the public_id of the Connection, event_id the event's id, "+
		"type its type and error what failed; a failed read of the Connection comes before the event is "+
		"authenticated, so its line has neither event_id nor type. In poll mode the cursor stays and the batch is "+
		"polled again; in push mode the answer is 500 and the bridge sends the event again. Lines that keep coming "+
		"for one event mean that the database refuses it.",
	"connection", "event_id", "type", "error")

// BridgePollFailed is logged when a poll of the events of a Bridge Connection failed (C-22.FR-11, FR-24).
var BridgePollFailed = newEvent("bridge_poll_failed", LevelWarn, "C-22",
	"A call of pollEvents of a Bridge Connection failed after the retries of the background client class, the "+
		"cursor after a batch could not be stored, or the Connection's client could not be built: connection is "+
		"the public_id of the Connection, failures how many calls in a row failed — for a client that cannot be "+
		"built, how many reads of the Connections in a row found it so, counted for each version of the "+
		"Connection, which is not polled meanwhile — and error what failed, masked of the token and the push "+
		"secret. Logged at the first failure and every tenth; the poller backs off from 1 s to 1 min per call and "+
		"polls again from the stored cursor. A failed poll makes no Destination Broken.",
	"connection", "failures", "error")

// SlackPress is logged for each press of a Slack Connection that was confirmed (C-24.FR-10, FR-11, FR-17).
var SlackPress = newEvent("slack_press", LevelInfo, "C-24",
	"A press of a Slack Connection was handled after Slack had its confirmation — the 200 of the callback in http "+
		"mode or the receipt in Socket Mode. direct_message is the public_id of the direct message, empty for other "+
		"presses. other_user is a press by someone else. connection is the public_id of the Connection, group the "+
		"public_id of the Alert Group and command the "+
		"Command, once the signed action id is verified against the pressed message, the command alone for a test "+
		"message; outcome done or unchanged for a Command that ran, which is not answered but \"Still on it\", which "+
		"changes no message; refused, forbidden, not_linked, disabled or not_verified for a press that changed nothing "+
		"and was answered; expired for a press on a Reminder whose button was signed by a key that is no longer in the "+
		"Keyring, answered that the button has expired; test for a press of a test message, answered that nothing "+
		"changed; ignored for another kind of interaction, confirmed and not answered; failed when a read or the "+
		"Command failed, or when the Connection could not be read and the callback answered 500. answer is how the "+
		"person was answered: ephemeral for chat.postEphemeral in the channel of the press, in the Thread of the Root "+
		"message for a press on a Reminder, or response_url in a direct chat or when the ephemeral failed; absent "+
		"when nothing was answered. error says why the press failed or why its answer was not made, with the tokens, "+
		"the Slack signing secret and the response_url masked; an answer that fails both ways is not made again.",
	"connection", "group", "direct_message", "command", "outcome", "answer", "error")

// SlackPressRejected is logged when the callback of Slack presses refused a request (C-24.FR-9, AC-11).
var SlackPressRejected = newEvent("slack_press_rejected", LevelWarn, "C-24",
	"A request to the callback of Slack presses in http mode was refused and changed nothing: connection is the "+
		"public_id of the Connection when it is known; reason why — bad_signature (X-Slack-Signature is missing or "+
		"is not the signature of the body under the Connection's Slack signing secret), stale "+
		"(X-Slack-Request-Timestamp is missing or further than slack.request_tolerance from Muster's real clock, "+
		"either way), unknown_connection (no Slack Connection with this id, or a deleted one) or wrong_mode (the "+
		"Connection receives its presses through Socket Mode), each answered 401 with the same body; no_payload "+
		"(the body has no payload that is a JSON object) or too_large (the body is over 1 MiB), each answered 400. "+
		"Lines that keep coming with bad_signature mean a wrong Slack signing secret or someone else's requests. "+
		"Never carries the signature, the Slack signing secret, the headers or the body.",
	"connection", "reason")

// SlackSocketConnected is logged at each hello of a Slack Connection's Socket Mode connection (C-24.FR-9, FR-17).
var SlackSocketConnected = newEvent("slack_socket_connected", LevelInfo, "C-24",
	"The Leader's Socket Mode connection of a Slack Connection received its hello: connection is the public_id of the "+
		"Connection, num_connections the connections of the Slack app that Slack counts, this one included, and held "+
		"how many of them the Leader holds for the Connection — two while a planned refresh overlaps the next "+
		"connection with the old one. The count beyond held is stored on the Connection for its check and page, "+
		"and the line is written once it was; error, when present, says that it could not be stored within 5 s, "+
		"and the next hello stores it again. A hello whose count the next hello replaces before it is stored "+
		"has no line: only the next one is stored and logged; nor has a store that the Leader's stop cut "+
		"short.",
	"connection", "num_connections", "held", "error")

// SlackSocketShared is logged when a hello counted connections of the Slack app beyond the Leader's (C-24.FR-2, FR-9).
var SlackSocketShared = newEvent("slack_socket_shared", LevelWarn, "C-24",
	"A hello of a Slack Connection's Socket Mode connection counted more connections of the Slack app than the Leader "+
		"holds: another program — usually another Connection or Muster installation on the same app — is connected "+
		"and takes some of its presses at random. connection is the public_id of the Connection and other_connections the "+
		"connections beyond the Leader's. Right after a Leader change Slack may still count the old Leader's "+
		"connection; a later hello clears the count. Use one Slack app for each Connection and share it with no other "+
		"Connection or installation.",
	"connection", "other_connections")

// SlackSocketFailed is logged when a Socket Mode connection of a Slack Connection failed or was refused (C-24.FR-9).
var SlackSocketFailed = newEvent("slack_socket_failed", LevelWarn, "C-24",
	"A Socket Mode connection of a Slack Connection could not be opened or ended without a planned refresh: "+
		"connection is the public_id of the Connection; reason dial (apps.connections.open failed, the address it "+
		"answered is not Slack's, the WebSocket handshake failed or the Connection's client could not be built), "+
		"hello_timeout (no hello within slack.hello_timeout), link_disabled (Socket Mode was turned off in the app's "+
		"settings), too_many_websockets (the app already has ten connections) or closed (the connection ended, a ping "+
		"got no pong within 10 s or a confirmation could not be written); backoff_seconds the wait before the next "+
		"connection, from 1 s doubling with jitter up to 5 min (slack.socket_backoff), never shorter than the "+
		"Retry-After of a rate-limited apps.connections.open, up to that cap, and reset by a hello once its "+
		"connection has lasted 30 s, or by a planned refresh — absent when the Connection's client could not be "+
		"built; error what failed, with the tokens and the address's query, the ticket among it, masked, absent for "+
		"hello_timeout, link_disabled and too_many_websockets. It counts against nothing and makes no Destination "+
		"Broken; presses made until the next hello are lost.",
	"connection", "reason", "backoff_seconds", "error")

// RequestLogWriteFailed is logged when a record of the Request log could not be written (C-23.FR-4, FR-7).
var RequestLogWriteFailed = newEvent("request_log_write_failed", LevelWarn, "C-23",
	"A record of the Request log could not be written — the database refused it, or its write ran past its 2 s "+
		"timeout — and was dropped; the request it records went on unchanged. direction and operation are the "+
		"record's, owner the public_id of its Connection or outgoing webhook Destination, empty without one, and "+
		"error the database error. The headers and bodies of the record are never logged; "+
		"muster_request_log_write_failures_total counts the dropped records.",
	"direction", "operation", "owner", "error")

// RequestLogPruned is logged when the Leader task request_log_pruning deleted records of the Request log
// (C-23.FR-4, FR-7).
var RequestLogPruned = newEvent("request_log_pruned", LevelInfo, "C-23",
	"The Leader task request_log_pruning deleted, in batches, records of the Request log older than "+
		"request_log.max_age or past the newest request_log.max_records of their Connection, of their outgoing "+
		"webhook Destination or of the records without an owner: rows is how many it deleted in one run. Not "+
		"logged when a run deleted nothing.",
	"rows")

// StormStarted is logged when a Route's new Alert Groups start a Storm (C-11.FR-6).
var StormStarted = newEvent("storm_started", LevelInfo, "C-11",
	"The new Alert Groups of a Route exceeded route.storm_threshold within a minute and started a Storm: route is the "+
		"public_id of the Route, and alert_groups and urgent are the Storm's own counts at its start, as storm_ended "+
		"has them at its end: the new Alert Groups it counted, 1 (the one that started it), and how many of them were "+
		"Urgent, 1 or 0. Each Destination of the Route gets a Storm summary and only Urgent Alert Groups are posted "+
		"one by one until it calms down. Logged once the change that started it committed.",
	"route", "alert_groups", "urgent")

// StormEnded is logged when a Storm ends after delivery.storm_calm_period below the threshold (C-11.FR-6).
var StormEnded = newEvent("storm_ended", LevelInfo, "C-11",
	"A Storm ended after its Route stayed at or below route.storm_threshold for delivery.storm_calm_period: route is the "+
		"public_id of the Route, and alert_groups and urgent are the Storm's own counts at its end, as storm_started "+
		"has them at its start: the new Alert Groups it counted and how many of them were Urgent. The Storm summary "+
		"shows its final state and the Alert Groups still open are posted Quietly.",
	"route", "alert_groups", "urgent")

// IngestReplayed is logged when muster ingest replay set Stored Snapshots back to pending.
var IngestReplayed = newEvent("ingest_replayed", LevelInfo, "C-06",
	"muster ingest replay set the Stored Snapshots received within the period back to pending, for processing again: "+
		"actor is the --actor name, since the period as given, integration the public_id of the Integration it was "+
		"limited to, empty for all, and count how many Stored Snapshots it set back.",
	"actor", "since", "integration", "count")

// DevClockLoaded is logged when a process in development mode reads the development clock: at start and after each
// change on any replica.
var DevClockLoaded = newEvent("dev_clock_loaded", LevelInfo, "C-01",
	"Development mode only: this process runs on the development clock, offset_seconds ahead of the system time, as "+
		"stored in the database for every replica; logged at start and after each advance.",
	"offset_seconds")

// DevClockLoadFailed is logged when a process in development mode could not read the development clock after a
// change.
var DevClockLoadFailed = newEvent("dev_clock_load_failed", LevelWarn, "C-01",
	"Development mode only: the development clock could not be read after a change on another replica; this process "+
		"keeps its offset until the next change or the next LISTEN.",
	"error")

// IcalFeedNotFound is logged when a request for an iCal feed answers 404 (C-27.FR-10).
var IcalFeedNotFound = newEvent("ical_feed_not_found", LevelInfo, "C-27",
	"A request for a personal iCal feed answered 404: its token is malformed, unknown or revoked, or its User is "+
		"disabled or deleted. path is the path with the token masked, /ical/[redacted].ics, and user the public_id of "+
		"the User when the token names one.",
	"path", "user")

// IcalFeedFailed is logged when a request for an iCal feed fails (C-27.FR-10).
var IcalFeedFailed = newEvent("ical_feed_failed", LevelError, "C-27",
	"A request for a personal iCal feed answered 500: the feed or the Results of the Schedules could not be read. "+
		"path is the path with the token masked, /ical/[redacted].ics, user the public_id of the User when it is "+
		"known, and error what failed; calendar applications fetch the feed again later.",
	"path", "user", "error")

// MaintenanceReleaseUnexplained is logged when an Alert Group stopped being kept back at its own moment although
// nothing that releases it changed (C-34.FR-8, FR-13): a broken invariant of the decision, recorded rather than failed.
var MaintenanceReleaseUnexplained = newEvent("maintenance_release_unexplained", LevelWarn, "C-34",
	"An Alert Group kept back by Maintenance windows that are all still active was released at its own moment "+
		"although no Team or Alert joined it, it did not move and not every window lets Urgent Alert Groups through, "+
		"which the rules say cannot happen. The release is recorded all the same, so that the change behind it, such "+
		"as a Snapshot, completes, with cause, here urgent, which names no window's end, naming the first window that "+
		"kept it back; group is the public_id of the Alert Group and windows how many windows kept it back. Report it "+
		"with the Alert Group's Timeline and its windows.",
	"group", "windows", "cause")

// MaintenanceWindowStarted is logged once the start of a Maintenance window reached the open Alert Groups its object
// covers (C-34.FR-5, FR-22).
var MaintenanceWindowStarted = newEvent("maintenance_window_started", LevelInfo, "C-34",
	"A Maintenance window started and every open Alert Group its object covers was decided, on whichever replica "+
		"walked its work row: window is the public_id of the window, object_type its object's type (integration, "+
		"route or team) and object that object's public_id, and affected_count how many Alert Groups it started to "+
		"keep back, 0 when the window had ended or been closed before its start was walked.",
	"window", "object_type", "object", "affected_count")

// MaintenanceWindowEnded is logged once the end of a Maintenance window reached the Alert Groups it kept back
// (C-34.FR-5, FR-16, FR-22).
var MaintenanceWindowEnded = newEvent("maintenance_window_ended", LevelInfo, "C-34",
	"A Maintenance window ended and every Alert Group it kept back was decided again, on whichever replica walked "+
		"its work row: window, object_type and object name the window and its object as in "+
		"maintenance_window_started, cause is window_ended at its end, window_closed at an early close or "+
		"window_deleted at the deletion of its object, and affected_count how many Alert Groups it stopped keeping "+
		"back; one that another window still keeps back is not counted. A change that lets Urgent Alert Groups "+
		"through releases them without this line.",
	"window", "object_type", "object", "cause", "affected_count")

// Event is a registered log event. Its zero value is not registered, and the logger refuses it.
type Event struct {
	def *eventDef
}

type eventDef struct {
	name  string
	level Level
	// also are the other levels of an event that LogAt writes at a level chosen by the caller.
	also        []Level
	capability  string
	description string
	fields      []string
}

func (d *eventDef) levels() []Level {
	return append([]Level{d.level}, d.also...)
}

// EventInfo describes a registered event for the reference page.
type EventInfo struct {
	Name  string
	Level Level
	// Levels are all the levels of the event, Level first; an event with more than one is logged with LogAt.
	Levels      []Level
	Fields      []string
	Capability  string
	Description string
}

var (
	registry []*eventDef

	snakeCaseRe  = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	capabilityRe = regexp.MustCompile(`^C-[0-9]{2}$`)

	// reservedKeys are written by the logger itself on every line.
	reservedKeys = []string{"time", "level", "event", "msg"}
)

func newEvent(name string, level Level, capability, description string, fields ...string) Event {
	def := &eventDef{name: name, level: level, capability: capability, description: description, fields: fields}
	registry = append(registry, def)
	return Event{def: def}
}

// newEventAt declares an event whose level the caller chooses among levels, the first being its usual one.
func newEventAt(levels []Level, name, capability, description string, fields ...string) Event {
	e := newEvent(name, levels[0], capability, description, fields...)
	e.def.also = levels[1:]
	return e
}

// Name is the event's name, as written in the event key of its lines.
func (e Event) Name() string {
	if e.def == nil {
		return ""
	}
	return e.def.name
}

func (d *eventDef) declares(field string) bool {
	return slices.Contains(d.fields, field)
}

// Events returns the registered events sorted by name, and an error naming every invalid declaration.
func Events() ([]EventInfo, error) {
	return describe(registry)
}

func describe(defs []*eventDef) ([]EventInfo, error) {
	infos := make([]EventInfo, 0, len(defs))
	for _, d := range defs {
		infos = append(infos, EventInfo{
			Name:        d.name,
			Level:       d.level,
			Levels:      d.levels(),
			Fields:      slices.Clone(d.fields),
			Capability:  d.capability,
			Description: d.description,
		})
	}
	slices.SortFunc(infos, func(a, b EventInfo) int { return strings.Compare(a.Name, b.Name) })
	return infos, validate(infos)
}

func validate(infos []EventInfo) error {
	var errs []error
	seen := map[string]bool{}
	for _, e := range infos {
		bad := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("log event %q: %s", e.Name, fmt.Sprintf(format, args...)))
		}
		if !snakeCaseRe.MatchString(e.Name) {
			bad("the name is not snake_case")
		}
		if seen[e.Name] {
			bad("declared twice")
		}
		seen[e.Name] = true
		levels := map[Level]bool{}
		for _, l := range append([]Level{e.Level}, e.Levels...) {
			if !l.valid() {
				bad("level %d is not INFO, WARN or ERROR", int(l))
			}
		}
		for _, l := range e.Levels {
			if levels[l] {
				bad("level %s is declared twice", l)
			}
			levels[l] = true
		}
		if !capabilityRe.MatchString(e.Capability) {
			bad("capability %q is not a capability ID such as C-02", e.Capability)
		}
		if strings.TrimSpace(e.Description) == "" {
			bad("the description is empty")
		}
		fields := map[string]bool{}
		for _, f := range e.Fields {
			switch {
			case !snakeCaseRe.MatchString(f):
				bad("field %q is not snake_case", f)
			case slices.Contains(reservedKeys, f):
				bad("field %q is reserved for the logger", f)
			case fields[f]:
				bad("field %q is declared twice", f)
			}
			fields[f] = true
		}
	}
	return errors.Join(errs...)
}

// FallbackTemplateUsed is logged when a template of a Route failed while rendering a message and the Fallback
// template stood in for it (C-12.FR-6, ADR-0012), or when the Route's stored message layout no longer reads and
// Muster's default stood in for it (C-38.FR-1).
var FallbackTemplateUsed = newEvent("fallback_template_used", LevelWarn, "C-12",
	"A template of a Route failed. An active Message profile substitutes only the failed part and reports its "+
		"channel, block and slot in error. Earlier messages use the Fallback template and may report a line and column. "+
		"The route and group fields hold public IDs. The template field holds a compatible kind. The Route shows "+
		"a template error and MusterTemplateError fires until the last failure recovers or retires. With template "+
		"message_layout, the Route's stored message layout no longer reads — a layout of a later version — so the "+
		"Root message renders in Muster's default layout, without a template error or MusterTemplateError, and error "+
		"says why. Logged once the change committed.",
	"route", "group", "template", "error")

// TemplateRecovered is logged when a template of a Route that kept failing rendered again (C-12.FR-6).
var TemplateRecovered = newEvent("template_recovered", LevelInfo, "C-12",
	"The last failing part of a Route recovered or left use. The route field holds the public ID and template "+
		"the previous kind. The Route warning clears and MusterTemplateError resolves. Logged once the change "+
		"committed.",
	"route", "template")

// LinkRuleFailed is logged when the URL template of a Link rule failed while computing the links of an Alert Group
// (C-12.FR-6, FR-9).
var LinkRuleFailed = newEvent("link_rule_failed", LevelWarn, "C-12",
	"The URL template of a Link rule failed while computing the links of an Alert Group, so the rule's link is left "+
		"out and muster_template_errors_total{template=\"link_rule\"} grows: link_rule is the public_id of the Link "+
		"rule, route the public_id of the Alert Group's Route, group the public_id of the Alert Group and error what "+
		"failed, with its line and column. Logged once per rule and Alert Group on each replica; the counter grows "+
		"at every failure.",
	"link_rule", "route", "group", "error")

// OIDCSecretExpiring is logged when the Leader raises MusterOIDCSecretExpiring (C-19.FR-5).
var OIDCSecretExpiring = newEvent("oidc_secret_expiring", LevelWarn, "C-19",
	"The OIDC client secret expires within oidc.secret_expiry_lead, so MusterOIDCSecretExpiring is raised: "+
		"expires_on is the expiry date entered in the OIDC settings. Logged once per raise.",
	"expires_on")

// OutgoingHeartbeatFailed is logged when a send of the outgoing heartbeat failed (C-19.FR-7).
var OutgoingHeartbeatFailed = newEvent("outgoing_heartbeat_failed", LevelWarn, "C-19",
	"A send of the outgoing heartbeat to the dead man's switch failed and is not retried; the next interval sends "+
		"again. error says what failed, without the URL. Logged at every failed send.",
	"error")

// OutgoingHeartbeatRecovered is logged when the outgoing heartbeat succeeded after a failed send (C-19.FR-7).
var OutgoingHeartbeatRecovered = newEvent("outgoing_heartbeat_recovered", LevelInfo, "C-19",
	"A send of the outgoing heartbeat succeeded after a failed one.")

// ScheduleGapDetected is logged when the Leader's gap scan raises MusterScheduleGap for a Schedule (C-27.FR-7).
var ScheduleGapDetected = newEvent("schedule_gap_detected", LevelWarn, "C-27",
	"A Schedule whose gap alert is active has a gap now or one that starts within schedule.gap_alert_horizon, so the "+
		"Leader's gap scan raises MusterScheduleGap: schedule is the public_id of the Schedule, team that of its Team "+
		"and gap_start when the nearest gap starts. Logged once per raise.",
	"schedule", "team", "gap_start")

// ScheduleGapCleared is logged when the Leader's gap scan resolves MusterScheduleGap of a Schedule (C-27.FR-7).
var ScheduleGapCleared = newEvent("schedule_gap_cleared", LevelInfo, "C-27",
	"MusterScheduleGap of a Schedule resolves: no gap of it is current or starts within schedule.gap_alert_horizon, "+
		"its gap alert is no longer active, or it was deleted. schedule is the public_id of the Schedule and team that "+
		"of its Team. Logged once per resolve.",
	"schedule", "team")

// EscalationRunStarted is logged for each run of an Escalation chain that starts on an Alert Group (C-32.FR-5).
var EscalationRunStarted = newEvent("escalation_run_started", LevelInfo, "C-32",
	"A run of an Escalation chain started on an Alert Group at its first step, at its first Publication, at its "+
		"creation without a Destination that reaches it, when it became firing again, or for a rise or a Team that "+
		"joined: group is the public_id of the Alert Group, chain that of the chain and run that of the run.",
	"group", "chain", "run")

// EscalationRunStopped is logged for each running run of an Escalation chain that a change of its Alert Group stopped
// (C-32.FR-5).
var EscalationRunStopped = newEvent("escalation_run_stopped", LevelInfo, "C-32",
	"A run of an Escalation chain stopped before its last step: group is the public_id of the Alert Group, chain "+
		"that of the chain, empty once it was deleted, run that of the run and command acknowledge, snooze, resolve "+
		"or started_over.",
	"group", "chain", "run", "command")

// EscalationRunStepLimit is logged for a run of an Escalation chain that reached the most steps a run makes, as
// repeats nested without a wait can, and ran out there (C-32.FR-15).
var EscalationRunStepLimit = newEvent("escalation_run_step_limit", LevelWarn, "C-32",
	"A run of an Escalation chain made the most steps a run makes, escalation.MaxStepsPerRun, as repeats nested "+
		"without a wait between them can, and ran out there as after its last step, so that its Alert Group becomes "+
		"Unclaimed: group is the public_id of the Alert Group, chain that of the chain, empty once it was deleted, run "+
		"that of the run and steps how many steps it made and skipped. Review the repeats of the chain.",
	"group", "chain", "run", "steps")

// EscalationRunRanOut is logged for each run of an Escalation chain that passed its last step (C-32.FR-7).
var EscalationRunRanOut = newEvent("escalation_run_ran_out", LevelInfo, "C-32",
	"A run of an Escalation chain passed its last step without an acknowledgement: group is the public_id of the "+
		"Alert Group, chain that of the chain, empty once it was deleted, and run that of the run.",
	"group", "chain", "run")
