// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.Base64;

// Runs as the child of the Swift test. Only synthetic ciphertext crosses stdout.
final class ReaderFixture {
  public static void main(String[] args) throws Exception {
    var share = LiveLocSeal.create();
    long end = Long.parseLong(args[1]);
    var fix = LiveLocSeal.Message.fix(1, 10, 20, 12, end - 1000, end, 5);
    System.out.println(share.id);
    System.out.println(LiveLocSeal.wrapReader(share, end, args[0]));
    System.out.println(Base64.getEncoder().encodeToString(LiveLocSeal.seal(share, fix)));
  }
}
