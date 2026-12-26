// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
#pragma once

#include "PadSQL.h"
#include "../../../vendor/github.com/marcelocantos/sqlpipe/swift/Sources/CSqlpipe/include/sqlpipe_capi.h"
#include <stdlib.h>

// The pad's one database (docs/sqlpipe-model.md, "Topology"), shared by JNI and
// Swift. It holds the pad's own tables, which go up to the service from a Master,
// and the service's, which come down to it into a Replica. Both are on the one
// connection that writes.
//
// The service names its tables, and the names are kept in _jevons_incoming. That
// list is what tells the two apart, so:
//   - the Replica is never opened without it. sqlpipe reads an empty filter as
//     every table, and a Replica of every table drops those its master lacks:
//     here, the owner's drafts;
//   - a name the pad itself writes is refused, with every other name in the list;
//   - only tables on it are ever dropped.

#define PAD_DOWN_KEY "down_seq"
#define PAD_INCOMING "_jevons_incoming"
#define PAD_MAX_INCOMING 1024

typedef struct { char *text; size_t size; } pad_error;

typedef struct { char **at; int count; } pad_names;

static inline void pad_names_free(pad_names *names) {
    for (int i = 0; i < names->count; ++i) sqlite3_free(names->at[i]);
    sqlite3_free(names->at);
    names->at = NULL;
    names->count = 0;
}

static inline int pad_names_add(pad_names *names, const char *name, int length) {
    char **grown = (char **)sqlite3_realloc(names->at, (names->count + 1) * (int)sizeof(char *));
    if (!grown) return 0;
    names->at = grown;
    char *copy = sqlite3_mprintf("%.*s", length, name);
    if (!copy) return 0;
    names->at[names->count++] = copy;
    return 1;
}

static inline int pad_names_has(const pad_names *names, const char *name) {
    for (int i = 0; i < names->count; ++i)
        if (!sqlite3_stricmp(names->at[i], name)) return 1;
    return 0;
}

static inline int pad_say(pad_error why, const char *text) {
    sqlite3_snprintf((int)why.size, why.text, "%s", text ? text : "out of memory");
    pad_whole_utf8(why.text);
    return 0;
}

// Runs a statement built by sqlite3_mprintf, and frees it.
static inline int pad_run(sqlite3 *db, char *sql, pad_error why) {
    int ok = sql && sqlite3_exec(db, sql, NULL, NULL, NULL) == SQLITE_OK;
    if (!ok) pad_say(why, sql ? sqlite3_errmsg(db) : NULL);
    sqlite3_free(sql);
    return ok;
}

// The first column of a query's rows.
static inline int pad_read_names(sqlite3 *db, const char *sql, pad_names *names, pad_error why) {
    sqlite3_stmt *stmt = NULL;
    int rc = sqlite3_prepare_v2(db, sql, -1, &stmt, NULL), ok = rc == SQLITE_OK;
    while (ok && (rc = sqlite3_step(stmt)) == SQLITE_ROW)
        ok = pad_names_add(names, (const char *)sqlite3_column_text(stmt, 0), sqlite3_column_bytes(stmt, 0));
    if (!ok || rc != SQLITE_DONE) ok = pad_say(why, sqlite3_errmsg(db));
    sqlite3_finalize(stmt);
    return ok;
}

static inline int pad_incoming(sqlite3 *db, pad_names *names, pad_error why) {
    return pad_read_names(db, "SELECT name FROM main." PAD_INCOMING " ORDER BY name", names, why);
}

// The pad's own tables: every one that is neither the service's nor a library's.
static inline int pad_own(sqlite3 *db, pad_names *names, pad_error why) {
    return pad_read_names(db,
        "SELECT name FROM main.sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite~_%' ESCAPE '~' "
        "AND name NOT LIKE '~_%' ESCAPE '~' AND name NOT IN (SELECT name FROM main." PAD_INCOMING ") ORDER BY name",
        names, why);
}

// Once, when the database is opened for writing.
static inline int pad_channels_ready(sqlite3 *db, pad_error why) {
    return pad_run(db, sqlite3_mprintf("CREATE TABLE IF NOT EXISTS main." PAD_INCOMING
                                       " (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE)"), why);
}

static inline int pad_failed(sqlpipe_error err, pad_error why) {
    if (err.code == 0) return 0;
    pad_say(why, err.msg ? err.msg : "sqlpipe error");
    sqlpipe_free_error(err);
    return 1;
}

// Opens the Master over the pad's own tables as they are now, in place of the one
// in *master: it follows the tables it found when it opened. One Master cannot be
// opened beside another, so a failure can leave *master NULL: open it again before
// it is used.
static inline int pad_open_master(sqlite3 *db, sqlpipe_master **master, pad_error why) {
    pad_names own = {NULL, 0};
    int ok = pad_own(db, &own, why);
    if (ok && !own.count) ok = pad_say(why, "the pad has no table of its own");
    if (ok) {
        if (*master) sqlpipe_master_free(*master);
        *master = NULL;
        sqlpipe_master_config config;
        memset(&config, 0, sizeof config);
        config.table_filter = (const char **)own.at;
        config.table_filter_count = (size_t)own.count;
        ok = !pad_failed(sqlpipe_master_new(db, config, master), why);
    }
    pad_names_free(&own);
    return ok;
}

// Opens the Replica over the service's tables unless it is open. It stays NULL
// while the service has not named any.
static inline int pad_open_replica(sqlite3 *db, sqlpipe_replica **replica, pad_error why) {
    if (*replica) return 1;
    pad_names incoming = {NULL, 0};
    int ok = pad_incoming(db, &incoming, why);
    if (ok && incoming.count) {
        sqlpipe_replica_config config;
        memset(&config, 0, sizeof config);
        config.table_filter = (const char **)incoming.at;
        config.table_filter_count = (size_t)incoming.count;
        config.seq_key = PAD_DOWN_KEY;
        config.schema_policy = 1;  // adopt: a table the service changes needs no app release
        ok = !pad_failed(sqlpipe_replica_new(db, config, replica), why);
    }
    pad_names_free(&incoming);
    return ok;
}

static inline int pad_has_table(sqlite3 *db, const char *name) {
    return sqlite3_table_column_metadata(db, "main", name, NULL, NULL, NULL, NULL, NULL, NULL) == SQLITE_OK;
}

// Drops one of the service's tables, and what sqlpipe recorded of adopting it.
static inline int pad_drop_incoming(sqlite3 *db, const char *name, pad_error why) {
    return pad_run(db, sqlite3_mprintf("DROP TABLE IF EXISTS main.\"%w\"", name), why) &&
           pad_run(db, sqlite3_mprintf("DELETE FROM main." PAD_INCOMING " WHERE name = %Q", name), why) &&
           (!pad_has_table(db, "_sqlpipe_meta") ||
            pad_run(db, sqlite3_mprintf("DELETE FROM main._sqlpipe_meta WHERE key = 'adopted:%q'", name), why));
}

// sqlift records the schema it left, and would refuse one changed behind it.
static inline int pad_forget_schema(sqlite3 *db, pad_error why) {
    return !pad_has_table(db, "_sqlift_state") ||
           pad_run(db, sqlite3_mprintf("DELETE FROM main._sqlift_state WHERE key = 'schema_hash'"), why);
}

static inline int pad_end(sqlite3 *db, int ok, pad_error why) {
    if (ok) ok = pad_run(db, sqlite3_mprintf("COMMIT"), why);
    if (!ok) sqlite3_exec(db, "ROLLBACK", NULL, NULL, NULL);
    return ok;
}

// Takes the names the service gave for its tables ("a,b,c"). Returns 0 when they
// are the ones already known and the Replica stands; 1 when they are not, and the
// Replica is opened again over them (it must converge); -1 with the reason in `why`,
// and nothing changed, when one is the pad's own or is no table name.
static inline int pad_follow(sqlite3 *db, sqlpipe_replica **replica, const char *list, char *why_text, size_t why_size) {
    const pad_error why = {why_text, why_size};
    pad_names given = {NULL, 0}, held = {NULL, 0}, own = {NULL, 0};
    why_text[0] = 0;
    int ok = pad_incoming(db, &held, why) && pad_own(db, &own, why), result = -1;
    for (const char *at = list; ok; ) {
        const size_t n = strcspn(at, ",");
        size_t plain = strspn(at, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_");
        if (!n || n > 63 || plain < n || *at == '_' || (*at >= '0' && *at <= '9') || !sqlite3_strnicmp(at, "sqlite_", 7) ||
            given.count >= PAD_MAX_INCOMING) {
            ok = pad_say(why, "the service named a table no pad can hold");
            break;
        }
        if (!pad_names_add(&given, at, (int)n)) ok = pad_say(why, NULL);
        else if (pad_names_has(&own, given.at[given.count - 1])) {
            sqlite3_snprintf((int)why_size, why_text, "the service writes a table of the pad's own: %s", given.at[given.count - 1]);
            ok = 0;
        }
        at += n;
        if (!*at) break;
        ++at;
    }
    int same = ok && *replica && given.count == held.count;
    for (int i = 0; same && i < given.count; ++i) same = pad_names_has(&held, given.at[i]);
    if (same) result = 0;
    else if (ok) {
        if (*replica) sqlpipe_replica_free(*replica);
        *replica = NULL;
        ok = pad_run(db, sqlite3_mprintf("BEGIN IMMEDIATE"), why);
        if (ok) {
            int dropped = 0;
            for (int i = 0; ok && i < held.count; ++i)
                if (!pad_names_has(&given, held.at[i])) {
                    ok = pad_drop_incoming(db, held.at[i], why);
                    dropped = 1;
                }
            for (int i = 0; ok && i < given.count; ++i)
                ok = pad_run(db, sqlite3_mprintf("INSERT OR IGNORE INTO main." PAD_INCOMING " (name) VALUES (%Q)", given.at[i]), why);
            if (ok && dropped) ok = pad_forget_schema(db, why);
            ok = pad_end(db, ok, why);
        }
        if (ok && pad_open_replica(db, replica, why)) result = 1;
    }
    pad_names_free(&given);
    pad_names_free(&held);
    pad_names_free(&own);
    return result;
}

// Throws away the pad's copy of the service's tables, and nothing else, so that it
// converges from empty. The names go too: the service is asked for them again.
static inline int pad_forget_incoming(sqlite3 *db, sqlpipe_replica **replica, char *why_text, size_t why_size) {
    const pad_error why = {why_text, why_size};
    pad_names held = {NULL, 0};
    if (*replica) sqlpipe_replica_free(*replica);
    *replica = NULL;
    int ok = pad_incoming(db, &held, why) && pad_run(db, sqlite3_mprintf("BEGIN IMMEDIATE"), why);
    if (ok) {
        for (int i = 0; ok && i < held.count; ++i) ok = pad_drop_incoming(db, held.at[i], why);
        if (ok && pad_has_table(db, "_sqlpipe_meta"))
            ok = pad_run(db, sqlite3_mprintf("DELETE FROM main._sqlpipe_meta WHERE key = %Q OR key GLOB %Q",
                                             PAD_DOWN_KEY, PAD_DOWN_KEY "_*"), why);
        ok = ok && pad_forget_schema(db, why);
        ok = pad_end(db, ok, why);
    }
    pad_names_free(&held);
    return ok;
}

// Until 2026-12-25 the service's tables were in a database of their own. This
// copies one of its tables into the pad's, so that the conversation is there before
// the first sync. The two whose names are now the pad's alone are left out. Call it
// again while it returns 1; 0 is all of them, and -1 a failure, with the reason in
// `why`: every table is the service's to give again, so the caller lets the rest go.
// The Replica must not be open.
static inline int pad_import(sqlite3 *db, const char *path, char *why_text, size_t why_size) {
    const pad_error why = {why_text, why_size};
    sqlite3_stmt *stmt = NULL;
    int result = -1;
    why_text[0] = 0;
    sqlite3_limit(db, SQLITE_LIMIT_ATTACHED, 1);
    int ok = pad_run(db, sqlite3_mprintf("ATTACH DATABASE %Q AS pad_old", path), why);
    if (ok) {
        ok = sqlite3_prepare_v2(db,
            "SELECT o.name, o.sql FROM pad_old.sqlite_schema o WHERE o.type = 'table' AND o.sql IS NOT NULL "
            "AND o.name NOT LIKE 'sqlite~_%' ESCAPE '~' AND o.name NOT LIKE '~_%' ESCAPE '~' "
            "AND o.name NOT IN ('command_note', 'parked_draft') "
            "AND NOT EXISTS (SELECT 1 FROM main.sqlite_schema m WHERE m.name = o.name COLLATE NOCASE) LIMIT 1",
            -1, &stmt, NULL) == SQLITE_OK;
        const int rc = ok ? sqlite3_step(stmt) : SQLITE_ERROR;
        char *name = NULL, *make = NULL;
        if (rc == SQLITE_ROW) {
            name = sqlite3_mprintf("%s", sqlite3_column_text(stmt, 0));
            make = sqlite3_mprintf("%s", sqlite3_column_text(stmt, 1));
        } else if (rc == SQLITE_DONE) result = 0;
        else pad_say(why, sqlite3_errmsg(db));
        sqlite3_finalize(stmt);  // before the schema changes
        if (rc == SQLITE_ROW) {
            ok = name && make && pad_run(db, sqlite3_mprintf("BEGIN IMMEDIATE"), why);
            if (ok) {
                ok = pad_run(db, make, why);
                make = NULL;
                ok = ok && pad_run(db, sqlite3_mprintf("INSERT INTO main.\"%w\" SELECT * FROM pad_old.\"%w\"", name, name), why)
                        && pad_run(db, sqlite3_mprintf("INSERT INTO main." PAD_INCOMING " (name) VALUES (%Q)", name), why);
                ok = pad_end(db, ok, why);
            }
            if (ok) result = 1;
        }
        sqlite3_free(name);
        sqlite3_free(make);
        sqlite3_exec(db, "DETACH DATABASE pad_old", NULL, NULL, NULL);
    }
    sqlite3_limit(db, SQLITE_LIMIT_ATTACHED, 0);
    return result;
}

// The SQL policy's scope for reading the service's tables: "c,a,b,c", for
// sqlite3_free. NULL when out of memory or unreadable.
static inline char *pad_service_scope(sqlite3 *db) {
    char unused[8];
    const pad_error why = {unused, sizeof unused};
    pad_names incoming = {NULL, 0};
    char *scope = pad_incoming(db, &incoming, why) ? sqlite3_mprintf("c,") : NULL;
    for (int i = 0; scope && i < incoming.count; ++i) scope = sqlite3_mprintf("%z%s%s", scope, i ? "," : "", incoming.at[i]);
    pad_names_free(&incoming);
    return scope;
}
