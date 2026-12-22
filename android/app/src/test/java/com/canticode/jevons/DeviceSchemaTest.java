// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.List;
import org.junit.Test;

/** The tables a module may touch are every one declared, not the last caller's (2026-12-19). */
public final class DeviceSchemaTest {
  @Test
  public void aLaterDeclarationAddsItsTablesAndShutsNone() {
    List<String> first = List.of("CREATE TABLE owner_message (pk INTEGER)", "CREATE TABLE draft (pk INTEGER)");
    List<String> all = DeviceSchema.merge(first, List.of("CREATE TABLE inverter_module (pk INTEGER)"));
    assertEquals(",owner_message,draft,inverter_module", DeviceSchema.tables(all));
  }

  @Test
  public void aTableDeclaredAgainTakesItsNewShape() {
    List<String> all = DeviceSchema.merge(
        List.of("CREATE TABLE draft (pk INTEGER)"), List.of("CREATE TABLE draft (pk INTEGER, text TEXT)"));
    assertEquals(List.of("CREATE TABLE draft (pk INTEGER, text TEXT)"), all);
  }
}
