// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
#pragma once

#include "PadChannels.h"

// host.device_schema, shared by JNI and Swift: a module's table declarations.
//
// A table's CHECK, DEFAULT and generated-column expressions are module SQL that
// runs at every later write and read, and SQLite asks no authorizer then (nor,
// for a DEFAULT, ever). So no declaration reaches the device database until
// what it would leave there has been checked, away from it:
//   1. its statement is compiled on an empty database with no application
//      functions;
//   2. the change it asks for is made on a copy of the device database's schema;
//   3. each table's compiled INSERT and SELECT may call only the functions
//      pad_authorize allows a module (pad_allowed_function);
//   4. sqlpipe must open the copy, so the device database still opens.
// Then the same statements are run on the device database in one transaction.

#define PAD_SCHEMA_RESERVED "sqlpipe_"

static inline void pad_refuse(pad_error why, const char *table, const char *what) {
    sqlite3_snprintf((int)why.size, why.text, "%s: %s", table, what);
}

// Runs `sql`, which must be exactly one statement.
static inline int pad_one(sqlite3 *db, const char *table, const char *sql, pad_error why) {
    sqlite3_stmt *stmt = NULL, *more = NULL;
    const char *tail = NULL;
    int ok = 0;
    if (sqlite3_prepare_v2(db, sql, -1, &stmt, &tail) != SQLITE_OK) pad_refuse(why, table, sqlite3_errmsg(db));
    else if (!stmt || sqlite3_prepare_v2(db, tail, -1, &more, NULL) != SQLITE_OK || more)
        pad_refuse(why, table, "expected one statement");
    else {
        int rc;
        while ((rc = sqlite3_step(stmt)) == SQLITE_ROW) {}
        if (rc == SQLITE_DONE) ok = 1;
        else pad_refuse(why, table, sqlite3_errmsg(db));
    }
    sqlite3_finalize(more);
    sqlite3_finalize(stmt);
    return ok;
}

// The same, for a statement built by sqlite3_mprintf, which is freed.
static inline int pad_one_owned(sqlite3 *db, const char *table, char *sql, pad_error why) {
    int ok = sql && pad_one(db, table, sql, why);
    if (!sql) pad_refuse(why, table, "out of memory");
    sqlite3_free(sql);
    return ok;
}

// Whether `table` has a column `column`, or with NULL any column at all.
static inline int pad_has_column(sqlite3 *db, const char *table, const char *column) {
    sqlite3_stmt *stmt = NULL;
    char *sql = sqlite3_mprintf("PRAGMA main.table_info(\"%w\")", table);
    int has = 0;
    if (sql && sqlite3_prepare_v2(db, sql, -1, &stmt, NULL) == SQLITE_OK)
        while (!has && sqlite3_step(stmt) == SQLITE_ROW)
            has = !column || !sqlite3_stricmp((const char *)sqlite3_column_text(stmt, 1), column);
    sqlite3_finalize(stmt);
    sqlite3_free(sql);
    return has;
}

// What writing and reading `table` would call, from the compiled statements:
// this sees DEFAULT expressions, which the authorizer does not.
static inline int pad_check_functions(sqlite3 *db, const char *table, pad_error why) {
    static const char *const forms[] = {"EXPLAIN INSERT INTO main.\"%w\" DEFAULT VALUES",
                                        "EXPLAIN SELECT * FROM main.\"%w\""};
    for (size_t i = 0; i < sizeof(forms)/sizeof(*forms); ++i) {
        sqlite3_stmt *stmt = NULL;
        char *sql = sqlite3_mprintf(forms[i], table);
        int rc = sql ? sqlite3_prepare_v2(db, sql, -1, &stmt, NULL) : SQLITE_NOMEM;
        sqlite3_free(sql);
        if (rc != SQLITE_OK) {
            pad_refuse(why, table, sqlite3_errmsg(db));
            return 0;
        }
        while ((rc = sqlite3_step(stmt)) == SQLITE_ROW) {
            const char *opcode = (const char *)sqlite3_column_text(stmt, 1);
            if (!opcode || (strcmp(opcode, "Function") && strcmp(opcode, "PureFunc"))) continue;
            const char *call = (const char *)sqlite3_column_text(stmt, 5);  // "name(arguments)"
            size_t length = call ? strcspn(call, "(") : 0;
            if (call && pad_allowed_function(call, length)) continue;
            sqlite3_snprintf((int)why.size, why.text, "%s: the table calls %.*s(), which a module may not use",
                             table, (int)length, call ? call : "");
            sqlite3_finalize(stmt);
            return 0;
        }
        sqlite3_finalize(stmt);
        if (rc != SQLITE_DONE) {
            pad_refuse(why, table, "cannot check the declaration");
            return 0;
        }
    }
    return 1;
}

// A database in memory holding `from`'s schema and no rows.
static inline int pad_copy_schema(sqlite3 *from, sqlite3 *to, pad_error why) {
    sqlite3_stmt *stmt = NULL;
    if (sqlite3_prepare_v2(from,
            "SELECT sql, name FROM main.sqlite_schema WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite~_%' ESCAPE '~' ORDER BY rowid",
            -1, &stmt, NULL) != SQLITE_OK) {
        pad_refuse(why, "schema", sqlite3_errmsg(from));
        return 0;
    }
    int rc, ok = 1;
    while (ok && (rc = sqlite3_step(stmt)) == SQLITE_ROW)
        ok = pad_one(to, (const char *)sqlite3_column_text(stmt, 1), (const char *)sqlite3_column_text(stmt, 0), why);
    if (ok && rc != SQLITE_DONE) {
        pad_refuse(why, "schema", sqlite3_errmsg(from));
        ok = 0;
    }
    sqlite3_finalize(stmt);
    return ok;
}

// The statements that bring `copy` to what `statement` declares, run on `copy`
// and appended to `plan`. A new table is its own statement; a table already
// there gains the columns it lacks, as SQLite reads them from `probe`.
static inline int pad_plan(sqlite3 *probe, sqlite3 *copy, const char *table, const char *statement,
                           char ***plan, int *planned, pad_error why) {
    const int exists = pad_has_column(copy, table, NULL);
    sqlite3_stmt *columns = NULL;
    char *read = sqlite3_mprintf("PRAGMA main.table_info(\"%w\")", table);
    int ok = read && sqlite3_prepare_v2(probe, read, -1, &columns, NULL) == SQLITE_OK;
    sqlite3_free(read);
    if (!ok) pad_refuse(why, table, "cannot read the declaration");
    while (ok) {
        char *sql = NULL;
        if (!exists) sql = sqlite3_mprintf("%s", statement);
        else {
            if (sqlite3_step(columns) != SQLITE_ROW) break;
            const char *name = (const char *)sqlite3_column_text(columns, 1);
            const char *type = (const char *)sqlite3_column_text(columns, 2);
            const char *dflt = (const char *)sqlite3_column_text(columns, 4);
            if (pad_has_column(copy, table, name)) continue;
            // A plain name is written bare, as it always was; any other is quoted.
            const int plain = name[strspn(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_")] == 0 &&
                              *name && !(*name >= '0' && *name <= '9') && !sqlite3_keyword_check(name, (int)strlen(name));
            sql = sqlite3_mprintf(plain ? "ALTER TABLE %s ADD COLUMN %s%s%s%s%s%s" : "ALTER TABLE %s ADD COLUMN \"%w\"%s%s%s%s%s",
                                  table, name, type && *type ? " " : "", type ? type : "",
                                  sqlite3_column_int(columns, 3) ? " NOT NULL" : "",
                                  dflt ? " DEFAULT " : "", dflt ? dflt : "");
        }
        char **grown = sql ? (char **)sqlite3_realloc(*plan, (*planned + 1) * (int)sizeof(char *)) : NULL;
        if (!grown) {
            pad_refuse(why, table, "out of memory");
            sqlite3_free(sql);
            ok = 0;
            break;
        }
        *plan = grown;
        grown[(*planned)++] = sql;
        ok = pad_one(copy, table, sql, why);
        if (!exists) break;
    }
    sqlite3_finalize(columns);
    return ok;
}

static inline sqlite3 *pad_memory(void) {
    sqlite3 *db = NULL;
    if (sqlite3_open(":memory:", &db) == SQLITE_OK && pad_configure(db)) return db;
    sqlite3_close(db);
    return NULL;
}

// Applies `count` declarations to the device database `db`, each statements[i]
// a CREATE TABLE of tables[i] (the caller has matched it and refused the host's
// own names). Nothing is dropped. Returns 1 when the database changed, 0 when
// it already had it all, and -1 with the reason in `why_text`, the database
// then unchanged.
static inline int pad_declare(sqlite3 *db, int count, const char *const *tables, const char *const *statements,
                              char *why_text, size_t why_size) {
    const pad_error why = {why_text, why_size};
    sqlite3 *probe = pad_memory(), *copy = pad_memory();
    char **plan = NULL;
    int planned = 0, result = -1, ok = probe && copy;
    why_text[0] = 0;
    if (!ok) pad_refuse(why, "device_schema", "cannot open a database to check it on");
    ok = ok && pad_copy_schema(db, copy, why);
    // A table has one writer: one the service writes is not a module's to declare.
    pad_names incoming = {NULL, 0};
    if (ok && pad_has_table(db, PAD_INCOMING)) ok = pad_incoming(db, &incoming, why);
    for (int i = 0; ok && i < count; ++i)
        if (pad_names_has(&incoming, tables[i])) {
            pad_refuse(why, tables[i], "the service writes this table");
            ok = 0;
        }
    pad_names_free(&incoming);
    for (int i = 0; ok && i < count; ++i) {
        const char *table = tables[i], *statement = statements[i];
        for (const char *at = statement; ok && *at; ++at)
            if (!sqlite3_strnicmp(at, PAD_SCHEMA_RESERVED, sizeof PAD_SCHEMA_RESERVED - 1)) {
                pad_refuse(why, table, "the declaration contains \"" PAD_SCHEMA_RESERVED "\", a prefix reserved for sqlpipe");
                ok = 0;
            }
        ok = ok && pad_one_owned(probe, table, sqlite3_mprintf("DROP TABLE IF EXISTS main.\"%w\"", table), why)
                && pad_one(probe, table, statement, why)
                && pad_check_functions(probe, table, why);
        const int before = planned;
        ok = ok && pad_plan(probe, copy, table, statement, &plan, &planned, why);
        // What the change leaves behind, not only what the statement said.
        if (ok && planned > before) ok = pad_check_functions(copy, table, why);
    }
    if (ok && planned) {
        sqlpipe_master_config config;
        memset(&config, 0, sizeof config);
        sqlpipe_master *master = NULL;
        sqlpipe_error err = sqlpipe_master_new(copy, config, &master);
        if (err.code) {
            pad_refuse(why, "device_schema", err.msg ? err.msg : "sqlpipe cannot open the new schema");
            sqlpipe_free_error(err);
            ok = 0;
        } else {
            sqlpipe_master_free(master);
        }
    }
    if (ok && planned) {
        ok = pad_one(db, "device_schema", "BEGIN IMMEDIATE", why);
        if (ok) {
            for (int i = 0; ok && i < planned; ++i) ok = pad_one(db, "device_schema", plan[i], why);
            ok = ok && pad_one(db, "device_schema", "COMMIT", why);
            if (!ok) sqlite3_exec(db, "ROLLBACK", NULL, NULL, NULL);
        }
    }
    if (ok) result = planned > 0;
    else pad_whole_utf8(why_text);
    for (int i = 0; i < planned; ++i) sqlite3_free(plan[i]);
    sqlite3_free(plan);
    sqlite3_close(probe);
    sqlite3_close(copy);
    return result;
}
