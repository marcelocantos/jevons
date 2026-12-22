// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
#pragma once

#include "../../../vendor/github.com/marcelocantos/sqlpipe/swift/Sources/CSqlpipe/include/sqlite3.h"
#include <string.h>

// Shared by JNI and Swift. The schema primitive declares application tables.
// Raw statements never acquire the host's schema or replication privileges.
static inline int pad_configure(sqlite3 *db) {
    sqlite3_limit(db, SQLITE_LIMIT_ATTACHED, 0);
    int enabled = 0;
    return sqlite3_db_config(db, SQLITE_DBCONFIG_DEFENSIVE, 1, &enabled) == SQLITE_OK && enabled;
}

// Scope is "chat", or "r,name,..." / "w,name,..." for declared device tables.
// The caller owns this string until the statement has been finalized.
typedef struct { const char *names; int prepared; } pad_access;

static inline int pad_authorize(void *opaque, int op, const char *table, const char *column,
                                const char *database, const char *origin) {
    const pad_access *access = (const pad_access *)opaque;
    const char *scope = access->names;
    if (!scope || origin) return SQLITE_DENY;
    switch (op) {
    // sqlite3session records a write using its own table_info query.
    // No Luau PRAGMA can be prepared: this flag is only set after prepare.
    case SQLITE_PRAGMA:
        if (!access->prepared || *scope != 'w' || !table || (sqlite3_stricmp(table, "table_info") && sqlite3_stricmp(table, "table_xinfo")))
            return SQLITE_DENY;
        table = column;
        break;
    case SQLITE_SELECT: return SQLITE_OK;
    case SQLITE_FUNCTION: {
        const char *allowed[] = {"count","max","min","sum","length","coalesce","nullif","ifnull",
                                 "json_type","json_extract","json_remove","json_array_length","->","->>"};
        for (size_t i = 0; column && i < sizeof(allowed)/sizeof(*allowed); ++i)
            if (!sqlite3_stricmp(column, allowed[i])) return SQLITE_OK;
        return SQLITE_DENY;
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
    if (*scope == 'c') return SQLITE_OK;
    if (!sqlite3_stricmp(table,"pad_state") || !sqlite3_stricmp(table,"pad_log") ||
        !sqlite3_stricmp(table,"served_bundle")) return SQLITE_DENY;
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
