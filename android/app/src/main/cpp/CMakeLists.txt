# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
cmake_minimum_required(VERSION 3.22.1)
project(jevons_pad LANGUAGES C CXX)
set(LUAU_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../../../../../vendor/github.com/luau-lang/luau")
foreach(PART Common Ast Bytecode Compiler VM)
    file(GLOB PART_SOURCES CONFIGURE_DEPENDS "${LUAU_ROOT}/${PART}/src/*.cpp")
    list(APPEND LUAU_SOURCES ${PART_SOURCES})
    list(APPEND LUAU_INCLUDES "${LUAU_ROOT}/${PART}/include")
endforeach()
add_library(jevons_pad SHARED vm.cpp ${LUAU_SOURCES})
target_include_directories(jevons_pad PRIVATE ${LUAU_INCLUDES})
target_compile_features(jevons_pad PRIVATE cxx_std_17)
target_link_libraries(jevons_pad PRIVATE log)
target_compile_options(jevons_pad PRIVATE -O2 -Wall -Wextra)
target_link_options(jevons_pad PRIVATE "-Wl,-z,max-page-size=16384")

# sqlpipe replicas (🎯T115): sqlpipe's C API with the SQLite, LZ4 and sqldeep
# it ships. Both libraries are pinned submodules.
set(SQLPIPE_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../../../../../vendor/github.com/marcelocantos/sqlpipe/swift/Sources/CSqlpipe")
if(NOT EXISTS "${SQLPIPE_ROOT}/sqlpipe_capi.cpp")
    message(FATAL_ERROR "sqlpipe not found at ${SQLPIPE_ROOT}: run git submodule update --init")
endif()
file(GLOB SQLPIPE_DEEP CONFIGURE_DEPENDS "${SQLPIPE_ROOT}/deepparser/*.c")
list(FILTER SQLPIPE_DEEP EXCLUDE REGEX "lp_lempar\\.c$")
add_library(jevons_sqlpipe SHARED
    replica.cpp
    "${SQLPIPE_ROOT}/sqlite3.c"
    "${SQLPIPE_ROOT}/lz4.c"
    "${SQLPIPE_ROOT}/sqlpipe.cpp"
    "${SQLPIPE_ROOT}/sqlpipe_capi.cpp"
    ${SQLPIPE_DEEP})
target_include_directories(jevons_sqlpipe PRIVATE
    "${SQLPIPE_ROOT}" "${SQLPIPE_ROOT}/include" "${SQLPIPE_ROOT}/deepparser")
target_compile_definitions(jevons_sqlpipe PRIVATE
    SQLITE_ENABLE_SESSION SQLITE_ENABLE_PREUPDATE_HOOK SQLITE_ENABLE_DESERIALIZE SQLITE_THREADSAFE=1)
set_source_files_properties(replica.cpp "${SQLPIPE_ROOT}/sqlpipe.cpp" "${SQLPIPE_ROOT}/sqlpipe_capi.cpp"
    PROPERTIES COMPILE_OPTIONS "-std=c++2b")
target_compile_options(jevons_sqlpipe PRIVATE -O2)
target_link_options(jevons_sqlpipe PRIVATE "-Wl,-z,max-page-size=16384")
