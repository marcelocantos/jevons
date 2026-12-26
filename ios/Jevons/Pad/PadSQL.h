// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
#pragma once

#include "../../../vendor/github.com/marcelocantos/sqlpipe/swift/Sources/CSqlpipe/include/sqlite3.h"
#include <string.h>

// Shared by JNI and Swift. The schema primitive (PadSchema.h) declares application tables.
// Raw statements never acquire the host's schema or replication privileges.
static inline int pad_configure(sqlite3 *db) {
    sqlite3_limit(db, SQLITE_LIMIT_ATTACHED, 0);
    int enabled = 0;
    return sqlite3_db_config(db, SQLITE_DBCONFIG_DEFENSIVE, 1, &enabled) == SQLITE_OK && enabled;
}

// Scope is "chat" for a database that is only a copy (all of it may be read);
// "c,name,..." for the service's tables in the pad's own database; or "r,name,..."
// / "w,name,..." for the device tables a module declared.
// The caller owns this string until the statement has been finalized.
// `prepared` and `triggers` are pad_prepare's, and stay as it left them until the
// next pad_prepare or scope: SQLite preparing the statement again, and what
// sqlpipe_row_fits prepares while it runs, are judged under them.
typedef struct { const char *names; int prepared; int triggers; } pad_access;

// sqlpipe's Master refuses at the write a row no message could carry
// (sqlpipe.cpp, kRowFitsPrefix): after each insert and update of a table it
// publishes, a TEMP trigger named sqlpipe_fits_<owner>_<n> runs
//   SELECT sqlpipe_row_fits('<table>', NEW.rowid, <cookie>, '<owner>');
// and that function measures the row with its own statements, prepared while
// the module's write runs (so after `prepared` is set).
//
// SQLite's origin argument is a bare name: a trigger's, but equally a view's
// or a CTE's. A module can write `WITH sqlpipe_fits_c AS (SELECT ...)`, so the
// name proves nothing by itself. A CTE, view or alias the module names must be
// spelt in its statement (no quoting or escape can build a name from pieces:
// quotes only double themselves), so pad_prepare allows origins only to a
// statement that does not contain the prefix, in any case, anywhere. Then the
// only objects that can carry it are the host's: sqlpipe's triggers.
#define PAD_ROW_FITS_TRIGGER "sqlpipe_fits_"
#define PAD_ROW_FITS_FUNCTION "sqlpipe_row_fits"

// The functions a module's SQL may call, in a statement (pad_authorize) or in a
// table it declares (PadSchema.h).
static inline int pad_allowed_function(const char *name, size_t length) {
    static const char *const allowed[] = {"count","max","min","sum","length","coalesce","nullif","ifnull",
        "json_type","json_extract","json_remove","json_array_length","->","->>"};
    for (size_t i = 0; i < sizeof(allowed)/sizeof(*allowed); ++i)
        if (strlen(allowed[i]) == length && !sqlite3_strnicmp(name, allowed[i], (int)length)) return 1;
    return 0;
}

static inline int pad_authorize(void *opaque, int op, const char *table, const char *column,
                                const char *database, const char *origin) {
    const pad_access *access = (const pad_access *)opaque;
    const char *scope = access->names;
    if (!scope) return SQLITE_DENY;
    // A trigger's body is authorized as part of the module's statement, with
    // origin naming the trigger (or, for what a view or CTE holds, its name).
    // The module can make no trigger or view (every CREATE is denied below, and
    // device_schema runs only the table declarations PadSchema.h has checked)
    // and register no function, and
    // pad_prepare has ruled out a CTE or alias of the module's taking the name.
    // So a trigger may do exactly what sqlpipe's size checks do and no more:
    // select, call sqlpipe_row_fits, and read a table the module may write (any
    // such table, not only NEW). Any other origin, or anything else in one, is
    // denied; even a host trigger that took the name could only do that.
    if (origin) {
        if (!access->triggers || *scope != 'w' ||
            strncmp(origin, PAD_ROW_FITS_TRIGGER, sizeof PAD_ROW_FITS_TRIGGER - 1))
            return SQLITE_DENY;
        if (op == SQLITE_SELECT) return SQLITE_OK;
        if (op == SQLITE_FUNCTION)
            return column && !strcmp(column, PAD_ROW_FITS_FUNCTION) ? SQLITE_OK : SQLITE_DENY;
        if (op != SQLITE_READ) return SQLITE_DENY;
        // NEW.rowid and the like: the table is checked against the scope below.
    }
    switch (op) {
    // sqlite3session records a write using its own table_info query, and
    // sqlpipe_row_fits reads the columns (table_xinfo) and the schema cookie.
    // No Luau PRAGMA can be prepared: this flag is only set after prepare.
    case SQLITE_PRAGMA:
        if (!access->prepared || *scope != 'w' || !table) return SQLITE_DENY;
        if (!sqlite3_stricmp(table, "schema_version") && !column && database && !strcmp(database, "main"))
            return SQLITE_OK;  // read only: no value to set
        if (sqlite3_stricmp(table, "table_info") && sqlite3_stricmp(table, "table_xinfo"))
            return SQLITE_DENY;
        table = column;
        break;
    case SQLITE_SELECT: return SQLITE_OK;
    case SQLITE_FUNCTION: {
        // sqlpipe_row_fits measures a row with typeof, while the write runs.
        if (access->prepared && *scope == 'w' && column && !sqlite3_stricmp(column, "typeof"))
            return SQLITE_OK;
        return column && pad_allowed_function(column, strlen(column)) ? SQLITE_OK : SQLITE_DENY;
    }
    case SQLITE_INSERT: case SQLITE_UPDATE: case SQLITE_DELETE:
        if (*scope != 'w') return SQLITE_DENY;
        break;
    case SQLITE_READ:
        if (*scope == 'c' && table && !sqlite3_stricmp(table, "json_each")) return SQLITE_OK;
        break;
    default: return SQLITE_DENY;
    }
    if (!database || strcmp(database, "main") || !table || *table == '_' ||
        !sqlite3_strnicmp(table,"sqlite_",7) || !sqlite3_strnicmp(table,"pragma_",7)) return SQLITE_DENY;
    if (*scope == 'c' && scope[1] != ',') return SQLITE_OK;
    if (!sqlite3_stricmp(table,"pad_state") || !sqlite3_stricmp(table,"pad_log") ||
        (*scope != 'c' && !sqlite3_stricmp(table,"served_bundle"))) return SQLITE_DENY;
    for (const char *name = strchr(scope, ','); name; name = strchr(name, ',')) {
        ++name;
        size_t n = strcspn(name, ",");
        if (n == strlen(table) && !sqlite3_strnicmp(name, table, (int)n)) return SQLITE_OK;
    }
    return SQLITE_DENY;
}

static inline int pad_scope(sqlite3 *db, pad_access *access) {
    return sqlite3_set_authorizer(db, access ? pad_authorize : NULL, access);
}

static inline int pad_names_row_fits(const char *sql) {
    for (; *sql; ++sql)
        if (!sqlite3_strnicmp(sql, PAD_ROW_FITS_TRIGGER, sizeof PAD_ROW_FITS_TRIGGER - 1)) return 1;
    return 0;
}

// Prepares the first statement of `sql` under `access`, which pad_scope has
// installed. A module's statements and queries are prepared through here. Its
// table declarations are not (PadSchema.h checks those), and sqlpipe's query
// watch prepares a watched query again with no authorizer, after pad_watch_check
// has passed the same text.
static inline int pad_prepare(sqlite3 *db, pad_access *access, const char *sql,
                              sqlite3_stmt **stmt, const char **tail) {
    access->prepared = 0;
    access->triggers = !pad_names_row_fits(sql);
    int rc = sqlite3_prepare_v2(db, sql, -1, stmt, tail);
    access->prepared = 1;
    return rc;
}

// What to add to SQLite's words when pad_prepare under `access` returned `rc`:
// a bare "not authorized" does not tell a module that its text holds the name.
static inline const char *pad_why(const pad_access *access, int rc) {
    return rc == SQLITE_AUTH && !access->triggers
        ? " (the statement contains \"" PAD_ROW_FITS_TRIGGER "\", a prefix reserved for sqlpipe: "
          "rename it, or pass the text as a bound argument)"
        : "";
}

// Ends `text` on a whole UTF-8 character. A reason cut to fit its buffer can stop inside one, and
// such bytes are not text: JNI's modified UTF-8 refuses them (CheckJNI aborts the app).
static inline void pad_whole_utf8(char *text) {
    size_t n = strlen(text), start = n;
    while (start > 0 && n - start < 4 && ((unsigned char)text[start - 1] & 0xC0) == 0x80) --start;
    if (start == 0) return;
    const unsigned char lead = (unsigned char)text[start - 1];
    const size_t need = lead >= 0xF0 ? 4 : lead >= 0xE0 ? 3 : lead >= 0xC0 ? 2 : 1;
    if (n - (start - 1) < need) text[start - 1] = 0;
}

// Whether `sql` may be watched (host.device_watch) under `scope`: one query the
// policy allows and nothing after it, since what follows a first statement
// would never be looked at here. Returns 1, or 0 with the reason in `why`.
static inline int pad_watch_check(sqlite3 *db, const char *scope, const char *sql, char *why, size_t size) {
    pad_access access = {scope, 0, 0};
    sqlite3_stmt *stmt = NULL;
    const char *tail = NULL;
    if (pad_scope(db, &access) != SQLITE_OK) {
        sqlite3_snprintf((int)size, why, "cannot set SQL scope");
        return 0;
    }
    int rc = pad_prepare(db, &access, sql, &stmt, &tail);
    if (rc != SQLITE_OK) sqlite3_snprintf((int)size, why, "%s%s", sqlite3_errmsg(db), pad_why(&access, rc));
    else if (!stmt || !sqlite3_stmt_readonly(stmt) || !sqlite3_column_count(stmt) ||
             !tail || tail[strspn(tail, " \t\r\n;")])
        sqlite3_snprintf((int)size, why, "expected one query");
    else why[0] = 0;
    sqlite3_finalize(stmt);
    pad_scope(db, NULL);
    pad_whole_utf8(why);
    return !why[0];
}
