// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { createElement, useRef } from 'react';
import { fireEvent, render, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { FrontierTable } from '../../components/FrontierTable';
import { ClippedBubble } from '../../components/AgentTranscript';
import { SPEAKER_GT, SPEAKER_LT, chromeModel, extractTargetIDs, looksLikeTargetAsk, planTargetAskFocus } from '../../frontier/targetAsk';
import { TargetAskContext } from '../../frontier/targetAskContext';
import { HIDE_GRACE_MS, InstantTip, nativeTitleForbidden } from '../../components/InstantTip';
import { MermaidVizPanel } from '../../components/MermaidVizPanel';
import { TargetHotspotTips } from '../../components/TargetHotspotTips';
import { paintUserHTML } from '../../conversation/paint';
import { FrontierRowsContext } from '../../frontier/rows';
import { linkifyTargetIDsInHTML } from '../../frontier/targetHotspot';
import {
  FANOUT_MARK,
  FRONTIER_API_PATH,
  clearFrontierTargetCache,
  formatDepMinigraph,
  formatMissingTargetMarkdown,
  formatStatus,
  formatTargetCardMarkdown,
  hoverCardMarkdown,
  toFrontierRows,
  type FrontierRow,
  type HoverCardCache,
} from '../../frontier/table';
import { playChromeSpec, playKickoffRequest, resolvePlayPO } from '../../frontier/play';
import { copyImageStatus, imageCopyPlan } from '../../conversation/mermaidClipboard';
import { family } from '../catalog';
import { describeOracle, itOracle } from '../harness';

const sample: FrontierRow = {
  id: 'T184',
  name: 'Full semantic frontier card',
  status: 'converging',
  value: 8,
  cost: 3,
  acceptance: ['Card shows acceptance list', 'Mermaid minigraph includes focus id'],
  context: 'Owner wants full target view with deps graph.',
  tags: ['ui', 'frontier'],
  depends_on: [{ id: 'T181', name: 'Rich hover' }],
  dependents: [{ id: 'T999', name: 'Downstream consumer' }],
  attestation: 'SHA abc1234 + green oracles',
  extra: { owner: 'jevons-po' },
};

/** GET /api/frontier shape — T181/T184/T326 must paint through toFrontierRows, not this object directly. */
const apiFrontierPayload = {
  targets: [
    {
      id: sample.id,
      name: sample.name,
      status: sample.status,
      value: sample.value,
      cost: sample.cost,
      acceptance: sample.acceptance,
      context: sample.context,
      tags: sample.tags,
      depends_on: sample.depends_on,
      dependents: sample.dependents,
      attestation: sample.attestation,
      extra: sample.extra,
    },
  ],
};

function cardSectionsFromMapper(data: unknown = apiFrontierPayload): { rows: FrontierRow[]; md: string } {
  const rows = toFrontierRows(data);
  return { rows, md: formatTargetCardMarkdown(rows[0]) };
}

function expectFullSemanticCard(text: string): void {
  expect(text).toMatch(/Status/);
  expect(text).toMatch(/Value \/ cost/);
  expect(text).toMatch(/Tags/);
  expect(text).toMatch(/Depends on/);
  expect(text).toMatch(/Dependents/);
  expect(text).toMatch(/Acceptance/);
}

function shownTips(container: HTMLElement): Element[] {
  return [...container.querySelectorAll('.instant-tip-show')];
}

function mockRect(el: Element, r: { left: number; top: number; right: number; bottom: number }): void {
  Object.defineProperty(el, 'getBoundingClientRect', {
    configurable: true,
    value: () => ({
      ...r,
      width: r.right - r.left,
      height: r.bottom - r.top,
      x: r.left,
      y: r.top,
      toJSON: () => r,
    }),
  });
}

function HotspotProbe(props: { text: string; rows: FrontierRow[] }) {
  const ref = useRef<HTMLDivElement>(null);
  const html = paintUserHTML(props.text, 'owner');
  return createElement(
    FrontierRowsContext.Provider,
    { value: props.rows },
    createElement(
      'div',
      null,
      createElement('div', { ref, className: 'msg-body', dangerouslySetInnerHTML: { __html: html } }),
      createElement(TargetHotspotTips, { containerRef: ref, html }),
    ),
  );
}

describeOracle(family('frontier'), () => {
  itOracle('T131', 'sidebar default tab order is Frontier then Transcript', () => {
    const panel = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../components/SidebarPanel.tsx'),
      'utf8',
    );
    const fi = panel.indexOf("id: 'frontier'");
    const ti = panel.indexOf("id: 'transcript'");
    expect(fi).toBeGreaterThanOrEqual(0);
    expect(ti).toBeGreaterThan(fi);
  });

  itOracle('T173', 'Frontier table is headerless with abbreviated status and fanout', () => {
    const { container } = render(createElement(FrontierTable, { rows: [sample] }));
    expect(container.querySelector('#frontier-table thead')).toBeNull();
    expect(container.querySelector('.ft-status')?.textContent).toBe(formatStatus('converging'));
    expect(formatStatus('converging')).toBe('Cv');
    expect(container.querySelector('.ft-fanout')?.textContent).toContain(FANOUT_MARK);
  });

  itOracle('T179', 'status glyph is normal case; id/fanout columns are tight', () => {
    expect(formatStatus('identified')).toBe('Id');
    expect(formatStatus('converging')).not.toBe(formatStatus('converging').toUpperCase());
  });

  itOracle('T181', 'ID/name hover is a rich markdown target card', () => {
    const { rows, md } = cardSectionsFromMapper();
    expectFullSemanticCard(md);
    const { container } = render(createElement(FrontierTable, { rows }));
    const idCell = container.querySelector('.ft-id [data-instant-tip-host]');
    expect(idCell).toBeTruthy();
    expect(nativeTitleForbidden(container.querySelector('.ft-id'))).toBe(true);
    fireEvent.pointerEnter(idCell!);
    const tip = container.querySelector('.instant-tip-show');
    expectFullSemanticCard(tip?.textContent || '');
    expect(tip?.textContent || '').toMatch(/T184/);
  });

  itOracle('T184', 'hover card is a full semantic card with mermaid minigraph', () => {
    const { rows, md } = cardSectionsFromMapper();
    expectFullSemanticCard(md);
    expect(md).toMatch(/```mermaid/);
    expect(md).toMatch(/graph LR/);
    expect(formatDepMinigraph(rows[0])).toMatch(/T184|T184_/);
    const stripped = toFrontierRows({
      targets: [{ id: 'T184', name: sample.name, status: sample.status }],
    });
    expect(formatTargetCardMarkdown(stripped[0])).not.toMatch(/Value \/ cost/);
    const { container } = render(createElement(FrontierTable, { rows }));
    fireEvent.pointerEnter(container.querySelector('.ft-id [data-instant-tip-host]')!);
    const tip = container.querySelector('.instant-tip-show');
    expectFullSemanticCard(tip?.textContent || '');
    expect(tip?.querySelector('strong, p, em')).toBeTruthy();
    expect(tip?.querySelector('.language-mermaid, .mermaid-diagram, code')).toBeTruthy();
    expect(tip?.textContent || '').toMatch(/Dependencies|T181|mermaid|graph LR/);
    const src = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../components/TargetHoverCard.tsx'),
      'utf8',
    );
    expect(src).toMatch(/parseAssistantMarkdown/);
    expect(src).toMatch(/renderMermaidIn/);
    const tipSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../components/InstantTip.tsx'),
      'utf8',
    );
    expect(tipSrc).toMatch(/placeCardRect/);
    expect(tipSrc).toMatch(/clampSelectors/);
    expect(tipSrc).toMatch(/props\.clampSelectors/);
    const tableSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../components/FrontierTable.tsx'),
      'utf8',
    );
    expect(tableSrc).toMatch(/placement="left-of-host"/);
  });

  itOracle('T650', 'ledger fields pass through as written; hover stays HTML-capable; T216 cites entities', () => {
    const raw = '<strong data-t650="1">interpreted</strong>';
    const row: FrontierRow = {
      id: 'T650',
      name: 'Ledger markdown',
      status: 'identified',
      acceptance: ['cite ' + raw],
    };
    const md = formatTargetCardMarkdown(row);
    expect(md).toContain(raw);
    expect(md).not.toMatch(/&lt;strong data-t650/);

    const { container } = render(createElement(FrontierTable, { rows: [row] }));
    fireEvent.pointerEnter(container.querySelector('.ft-id [data-instant-tip-host]')!);
    const tip = container.querySelector('.instant-tip-show');
    expect(tip?.querySelector('strong[data-t650="1"]')?.textContent).toBe('interpreted');

    const tableSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../frontier/table.ts'),
      'utf8',
    );
    expect(tableSrc).not.toMatch(/escapeHtml|sanitizeHtml|htmlEscape/i);
    expect(tableSrc).not.toMatch(/function\s+escape[A-Z]/);

    const yaml = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../../../bullseye.yaml'),
      'utf8',
    );
    const t216 = yaml.split(/\n  (?=T\d)/).find((b) => /^T216:/.test(b.trim()));
    expect(t216, 'T216 ledger block').toBeTruthy();
    const acc = /\n    acceptance:\n((?:    - [^\n]+\n)+)/.exec('\n' + t216);
    expect(acc, 'T216 acceptance').toBeTruthy();
    expect(acc![1]).not.toMatch(/<(strong|table|pre|code|h[1-6])\b/i);
    expect(acc![1]).toMatch(/&lt;strong&gt;/);
  });

  itOracle('T648', 'layout/mermaid resize is not a leave — no hide timer', () => {
    const src = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../components/InstantTip.tsx'),
      'utf8',
    );
    expect(src).not.toMatch(/setTimeout|setInterval/);
    expect(src).toMatch(/shouldDismissPointerSample/);
    expect(src).toMatch(/stickCardRect/);
    expect(src).toMatch(/stickyRef\.current\.side/);
    expect(src).not.toMatch(/props\.placement === 'left-of-host' && props\.clampSelectors/);
    expect(HIDE_GRACE_MS).toBe(0);
    const { container } = render(createElement(FrontierTable, { rows: [sample] }));
    const host = container.querySelector('.ft-id [data-instant-tip-host]')!;
    fireEvent.pointerEnter(host);
    const card = container.querySelector('.instant-tip-show') as HTMLElement;
    expect(card).toBeTruthy();
    mockRect(host, { left: 320, top: 200, right: 360, bottom: 226 });
    mockRect(card, { left: 100, top: 50, right: 300, bottom: 180 });
    fireEvent.pointerMove(document, { clientX: 200, clientY: 100 });
    expect(container.querySelector('.instant-tip-show')).toBeTruthy();
    mockRect(card, { left: 100, top: 0, right: 300, bottom: 90 });
    fireEvent.pointerMove(document, { clientX: 200, clientY: 100 });
    expect(container.querySelector('.instant-tip-show')).toBeTruthy();
  });

  itOracle(['T186', 'T187', 'T230'], 'card stays open on the card — no idle timeout, no hide grace', () => {
    const src = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../components/InstantTip.tsx'),
      'utf8',
    );
    expect(src).not.toMatch(/setTimeout|setInterval/);
    expect(src).toMatch(/pointermove/);
    expect(src).toMatch(/shouldDismissOutsideHitParts|computeHitParts/);
    expect(HIDE_GRACE_MS).toBe(0);
    const { container } = render(createElement(FrontierTable, { rows: [sample] }));
    const host = container.querySelector('.ft-id [data-instant-tip-host]')!;
    fireEvent.pointerEnter(host);
    const card = container.querySelector('.instant-tip-show') as HTMLElement;
    expect(card).toBeTruthy();
    mockRect(host, { left: 320, top: 200, right: 500, bottom: 220 });
    mockRect(card, { left: 100, top: 50, right: 300, bottom: 400 });
    fireEvent.pointerMove(document, { clientX: 200, clientY: 100 });
    expect(container.querySelector('.instant-tip-show')).toBeTruthy();
  });

  itOracle(['T231', 'T271'], 'host→card along the corridor stays; vertical leave dismisses immediately', () => {
    const { container } = render(createElement(FrontierTable, { rows: [sample] }));
    const host = container.querySelector('.ft-id > [data-instant-tip-host]')!;
    const idCell = container.querySelector('.ft-id')!;
    const row = host.closest('tr')!;
    expect(row).toBeTruthy();
    fireEvent.pointerEnter(host);
    const card = container.querySelector('.instant-tip-show') as HTMLElement;
    expect(card).toBeTruthy();
    mockRect(host, { left: 320, top: 200, right: 360, bottom: 226 });
    mockRect(idCell, { left: 312, top: 200, right: 408, bottom: 226 });
    mockRect(row, { left: 312, top: 200, right: 800, bottom: 226 });
    mockRect(card, { left: 100, top: 50, right: 300, bottom: 400 });
    fireEvent.pointerMove(document, { clientX: 310, clientY: 210 });
    expect(container.querySelector('.instant-tip-show')).toBeTruthy();
    fireEvent.pointerMove(document, { clientX: 400, clientY: 210 });
    expect(container.querySelector('.instant-tip-show')).toBeTruthy();
    fireEvent.pointerMove(document, { clientX: 310, clientY: 30 });
    expect(container.querySelector('.instant-tip-show')).toBeFalsy();
  });

  itOracle('T643', 'number-only open; ID-column height keeps the card', () => {
    const { container } = render(createElement(FrontierTable, { rows: [sample] }));
    const host = container.querySelector('.ft-id > [data-instant-tip-host]')!;
    const idCell = container.querySelector('.ft-id')!;
    const name = container.querySelector('.ft-name')!;
    const row = idCell.closest('tr')!;
    expect(row).toBeTruthy();
    expect(name.hasAttribute('data-instant-tip-host')).toBe(false);
    fireEvent.pointerEnter(name);
    expect(container.querySelector('.instant-tip-show')).toBeFalsy();
    fireEvent.pointerEnter(row);
    expect(container.querySelector('.instant-tip-show')).toBeFalsy();
    fireEvent.pointerEnter(idCell);
    const card = container.querySelector('.instant-tip-show') as HTMLElement;
    expect(card).toBeTruthy();
    // Ink is shorter than the cell; the ID host fills the cell height.
    mockRect(host, { left: 320, top: 206, right: 400, bottom: 218 });
    mockRect(idCell, { left: 312, top: 200, right: 408, bottom: 226 });
    mockRect(name, { left: 408, top: 200, right: 640, bottom: 226 });
    mockRect(row, { left: 312, top: 200, right: 800, bottom: 226 });
    mockRect(card, { left: 100, top: 50, right: 300, bottom: 400 });
    fireEvent.pointerMove(document, { clientX: 340, clientY: 201 });
    expect(container.querySelector('.instant-tip-show')).toBeTruthy();
    fireEvent.pointerMove(document, { clientX: 340, clientY: 228 });
    expect(container.querySelector('.instant-tip-show')).toBeFalsy();
    const css = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../cockpit.css'),
      'utf8',
    );
    const fill = css.match(/#frontier-table \.ft-id > \.has-instant-tip\s*\{[^}]*\}/);
    expect(fill?.[0]).toMatch(/height:\s*100%/);
    expect(fill?.[0]).toMatch(/width:\s*100%/);
  });

  itOracle('T649', 'finger is the ID column only — name and the rest of the row dismiss', () => {
    const { container } = render(createElement(FrontierTable, { rows: [sample] }));
    const host = container.querySelector('.ft-id > [data-instant-tip-host]')!;
    const idCell = container.querySelector('.ft-id')!;
    const name = container.querySelector('.ft-name')!;
    const status = container.querySelector('.ft-status')!;
    const tableSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../components/FrontierTable.tsx'),
      'utf8',
    );
    expect(tableSrc).not.toMatch(/persistHosts/);
    fireEvent.pointerEnter(host);
    const card = container.querySelector('.instant-tip-show') as HTMLElement;
    expect(card).toBeTruthy();
    mockRect(host, { left: 320, top: 206, right: 400, bottom: 218 });
    mockRect(idCell, { left: 312, top: 200, right: 408, bottom: 226 });
    mockRect(name, { left: 408, top: 200, right: 640, bottom: 226 });
    mockRect(status, { left: 640, top: 200, right: 720, bottom: 226 });
    mockRect(card, { left: 100, top: 50, right: 300, bottom: 400 });
    fireEvent.pointerMove(document, { clientX: 340, clientY: 210 });
    expect(container.querySelector('.instant-tip-show')).toBeTruthy();
    fireEvent.pointerMove(document, { clientX: 500, clientY: 210 });
    expect(container.querySelector('.instant-tip-show')).toBeFalsy();
    fireEvent.pointerEnter(host);
    expect(container.querySelector('.instant-tip-show')).toBeTruthy();
    fireEvent.pointerMove(document, { clientX: 680, clientY: 210 });
    expect(container.querySelector('.instant-tip-show')).toBeFalsy();
  });

  itOracle('T647', 'chat hover of a closed target paints ledger fields, not a phantom mermaid', async () => {
    expect(formatTargetCardMarkdown({ id: 'T6433', name: '', status: '' })).toBe(
      formatMissingTargetMarkdown('T6433'),
    );
    expect(formatTargetCardMarkdown({ id: 'T6433', name: '', status: '' })).not.toMatch(/mermaid/);
    expect(formatDepMinigraph({ id: 'T6433', name: '', status: '' })).toBe('');
    const achieved = toFrontierRows({
      targets: [
        {
          id: 'T1',
          name: 'Done base',
          status: 'achieved',
          acceptance: ['Closed still has text'],
          context: 'Still on disk.',
          attestation: 'SHA deadbeef',
          achieved: '2026-09-12',
        },
      ],
    })[0];
    expect(formatTargetCardMarkdown(achieved)).toMatch(/Status/);
    expect(formatTargetCardMarkdown(achieved)).toMatch(/Closed still has text/);
    expect(formatTargetCardMarkdown(achieved)).toMatch(/Still on disk/);
    const prev = globalThis.fetch;
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.includes('/api/frontier/target') && u.includes('T1')) {
        return new Response(JSON.stringify({ available: true, found: true, target: achieved }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (u.includes('/api/frontier/target')) {
        return new Response(JSON.stringify({ available: true, found: false }), { status: 404 });
      }
      return new Response('no', { status: 500 });
    }) as typeof fetch;
    try {
      const { container } = render(createElement(HotspotProbe, { text: 'see 🎯T1 please', rows: [] }));
      fireEvent.pointerEnter(container.querySelector('.target-hotspot')!);
      await waitFor(() => {
        const tip = container.querySelector('.instant-tip-show')?.textContent || '';
        expect(tip).toMatch(/Status/);
        expect(tip).toMatch(/Closed still has text/);
        expect(tip).toMatch(/Still on disk/);
      });
      const miss = render(createElement(HotspotProbe, { text: 'see 🎯T6433 please', rows: [] }));
      fireEvent.pointerEnter(miss.container.querySelector('.target-hotspot')!);
      await waitFor(() => {
        const tip = miss.container.querySelector('.instant-tip-show')?.textContent || '';
        expect(tip).toMatch(/Not in this ledger/);
        expect(tip).not.toMatch(/Dependencies/);
      });
    } finally {
      globalThis.fetch = prev;
      clearFrontierTargetCache();
    }
  });

  it('qualifies cross-repo target hotspots without losing bare local IDs', () => {
    const html = linkifyTargetIDsInHTML('<p>claudia/T177 and 🎯T177</p>');
    expect(html).toContain('data-target-repo="claudia"');
    expect(html).toContain('data-target-repo=""');
    expect(html).toContain('🎯claudia/T177');
    // 🎯T1056: the recommended 🎯repo/Tn and the accepted repo/🎯Tn both
    // qualify the target, and the 🎯 is not left behind as stray text.
    for (const form of ['🎯claudia/T177', 'claudia/🎯T177']) {
      const out = linkifyTargetIDsInHTML('<p>see ' + form + ' now</p>');
      expect(out).toContain('data-target-repo="claudia"');
      expect(out).toContain('>🎯claudia/T177<');
      expect(out).not.toMatch(/see 🎯</);
    }
    expect(linkifyTargetIDsInHTML('<p>T185/T186</p>')).not.toContain('data-target-repo="T185"');
  });

  itOracle('T326', 'chat 🎯Tn hotspots use the same InstantTip frontier-card chrome', () => {
    expect(linkifyTargetIDsInHTML('<p>see 🎯T184</p>')).toMatch(/target-hotspot/);
    expect(linkifyTargetIDsInHTML('<code>T184</code>')).not.toMatch(/target-hotspot/);
    const { rows } = cardSectionsFromMapper();
    const { container } = render(createElement(HotspotProbe, { text: 'see 🎯T184 please', rows }));
    const spot = container.querySelector('.target-hotspot');
    expect(spot).toBeTruthy();
    fireEvent.pointerEnter(spot!);
    const tip = container.querySelector('.instant-tip-show');
    expect(tip).toBeTruthy();
    expectFullSemanticCard(tip?.textContent || '');
    const tipSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../components/TargetHotspotTips.tsx'),
      'utf8',
    );
    expect(tipSrc).toMatch(/placement="toward-mid"/);
  });

  itOracle('T1058', 'tap outside dismisses without consuming the tap; same hotlink reopens', () => {
    const { container } = render(createElement(HotspotProbe, { text: 'see 🎯T184 please', rows: [sample] }));
    const spot = container.querySelector('.target-hotspot')!;
    const outside = container.querySelector('.msg-body')!;
    let clicks = 0;
    fireEvent.click(spot);
    outside.addEventListener('click', () => clicks++);
    expect(shownTips(container)).toHaveLength(1);
    fireEvent.pointerDown(outside);
    fireEvent.click(outside);
    expect(shownTips(container)).toHaveLength(0);
    expect(clicks).toBe(1);
    fireEvent.click(spot);
    expect(shownTips(container)).toHaveLength(1);
    fireEvent.touchStart(outside);
    expect(shownTips(container)).toHaveLength(0);
    fireEvent.click(spot);
    expect(shownTips(container)).toHaveLength(1);
  });

  itOracle('T1058', 'a pointerdown plus touchstart dismisses once without swallowing the outside click', () => {
    const onDismiss = vi.fn();
    const outsideClick = vi.fn();
    const { container } = render(createElement('div', null,
      createElement(InstantTip, { defaultOpen: true, content: 'Card', onDismiss }, 'Host'),
      createElement('button', { onClick: outsideClick }, 'Outside'),
    ));
    const outside = container.querySelector('button')!;
    fireEvent.pointerDown(outside);
    fireEvent.touchStart(outside);
    fireEvent.click(outside);
    expect(onDismiss).toHaveBeenCalledTimes(1);
    expect(outsideClick).toHaveBeenCalledTimes(1);
    expect(shownTips(container)).toHaveLength(0);
  });

  itOracle('T1058', 'inside card and active hotlink stay open; switching hotlinks and desktop hover work', () => {
    const other = { ...sample, id: 'T181', name: 'Other' };
    const { container } = render(createElement(HotspotProbe, { text: '🎯T184 and 🎯T181', rows: [sample, other] }));
    const spots = container.querySelectorAll('.target-hotspot');
    fireEvent.pointerEnter(spots[0]);
    expect(shownTips(container)[0]?.textContent).toContain('T184');
    const card = shownTips(container)[0];
    fireEvent.pointerDown(card);
    fireEvent.touchStart(card);
    fireEvent.pointerDown(spots[0]);
    expect(shownTips(container)).toHaveLength(1);
    fireEvent.pointerDown(spots[1]);
    fireEvent.click(spots[1]);
    expect(shownTips(container)).toHaveLength(1);
    expect(shownTips(container)[0]?.textContent).toContain('T181');
    fireEvent.pointerMove(document, { clientX: -100, clientY: -100 });
    expect(shownTips(container)).toHaveLength(0);
    fireEvent.pointerEnter(spots[1]);
    expect(shownTips(container)[0]?.textContent).toContain('T181');
  });

  itOracle('T1058', 'frontier InstantTip also dismisses on outside touch and retains desktop hover', () => {
    const { container } = render(createElement(FrontierTable, { rows: [sample] }));
    const host = container.querySelector('.ft-id [data-instant-tip-host]')!;
    fireEvent.pointerEnter(host);
    const card = shownTips(container)[0];
    fireEvent.pointerDown(card);
    expect(shownTips(container)).toHaveLength(1);
    fireEvent.touchStart(document.body);
    expect(shownTips(container)).toHaveLength(0);
    fireEvent.pointerEnter(host);
    expect(shownTips(container)).toHaveLength(1);
  });

  itOracle('T189', 'Escape closes the Frontier Graph panel', () => {
    const closed: string[] = [];
    render(createElement(MermaidVizPanel, { open: true, graphNonce: 1, onClose: () => closed.push('yes') }));
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(closed).toEqual(['yes']);
  });

  itOracle('T175', 'frontier hover is InstantTip-class, not a native title=', () => {
    const { container } = render(createElement(FrontierTable, { rows: [sample] }));
    expect(nativeTitleForbidden(container.querySelector('.ft-id'))).toBe(true);
    expect(nativeTitleForbidden(container.querySelector('.ft-name'))).toBe(true);
    fireEvent.pointerEnter(container.querySelector('.ft-id [data-instant-tip-host]')!);
    expect(container.querySelector('.instant-tip.instant-tip-show')).toBeTruthy();
  });

  itOracle('T203', 'only one InstantTip card is open at a time', () => {
    const other: FrontierRow = { ...sample, id: 'T181', name: 'Other' };
    const { container } = render(createElement(FrontierTable, { rows: [sample, other] }));
    const hosts = container.querySelectorAll('[data-instant-tip-host]');
    fireEvent.pointerEnter(hosts[0]);
    expect(shownTips(container).length).toBe(1);
    fireEvent.pointerEnter(hosts[2] || hosts[1]);
    expect(shownTips(container).length).toBe(1);
  });

  itOracle('T485', 'hover cards are built on first hover and reused until the row source changes', () => {
    const cache: HoverCardCache = {};
    const a = hoverCardMarkdown(cache, sample);
    const b = hoverCardMarkdown(cache, sample);
    expect(a).toBe(b);
    expect(cache.T184?.markdown).toBe(a);
    const changed = hoverCardMarkdown(cache, { ...sample, name: 'Renamed' });
    expect(changed).not.toBe(a);
  });

  itOracle.skip('T248', 'owner can drag-resize RHS width and the sidebar split', 'journey is the arbiter (J28 handle)');
  itOracle.skip('T280', 'Frontier Graph is owner-readable in one glance after hard-reload', 'named residual: pixel-identical chrome');
  itOracle.skip('T294', 'Frontier Graph fills the pane with legible nodes', 'named residual: pixel-identical chrome');
  itOracle.skip('T340', 'hierarchical ids fit without ellipsis; gutters are even', 'named residual: pixel-identical chrome');
  itOracle.skip('T174', 'Frontier table width is constrained to the RHS', 'named residual: pixel-identical chrome (with T340)');
  itOracle.skip('T177', 'Frontier columns do not overlap', 'named residual: pixel-identical chrome (with T340)');
  itOracle.skip('T331', 'hierarchical ids fit without ellipsis; id↔name gap is tight', 'named residual: pixel-identical chrome (with T340)');
  itOracle.skip('T332', 'column gutters are roughly even', 'named residual: pixel-identical chrome (with T340)');
  const playAgents = [
    { name: 'jevons', purpose: 'overseer' },
    { name: 'jevons-po', purpose: 'po', parent: 'jevons' },
    { name: 'squz-po', purpose: 'po', parent: 'jevons' },
    { name: 'jv-t184-card', purpose: 'work', parent: 'jevons-po', target_id: 'T184' },
    { name: 'ext-worker', purpose: 'work', parent: 'squz-po' },
  ];
  function fakeFetch() {
    const calls: { url: string; body: unknown }[] = [];
    let resolve!: (r: { ok: boolean; status: number }) => void;
    const pending = new Promise<{ ok: boolean; status: number }>((res) => (resolve = res));
    const fetcher = (url: string, init: { body: string }) => {
      calls.push({ url, body: JSON.parse(init.body) });
      return pending;
    };
    return { calls, fetcher, resolve };
  }

  itOracle('T182', 'each row has a play control that asks the PO to start that target', () => {
    const f = fakeFetch();
    const { container } = render(createElement(FrontierTable, { rows: [sample], fetcher: f.fetcher }));
    const btn = container.querySelector<HTMLButtonElement>('.ft-play-btn')!;
    expect(btn.getAttribute('aria-label')).toBe('Start work on 🎯T184');
    expect(btn.title).toBe('Start work via jevons-po');
    fireEvent.click(btn);
    expect(f.calls.length).toBe(1);
    expect(f.calls[0].url).toBe('/api/agents/jevons-po/send');
    const text = (f.calls[0].body as { text: string }).text;
    expect(text).toContain('Start work on frontier target 🎯T184');
    expect(text).toContain('target_id=T184');
    expect(text).toContain('Card shows acceptance list');
  });

  itOracle('T255', 'play kickoff targets the selected agent’s PO', () => {
    expect(resolvePlayPO({ agents: playAgents, selectedAgent: 'ext-worker' })).toBe('squz-po');
    expect(resolvePlayPO({ agents: playAgents, selectedAgent: 'jevons' })).toBe('jevons-po');
    expect(resolvePlayPO({ agents: playAgents, selectedAgent: 'squz-po' })).toBe('squz-po');
    const f = fakeFetch();
    const { container } = render(
      createElement(FrontierTable, { rows: [{ ...sample, id: 'T181' }], agents: playAgents, selectedAgent: 'ext-worker', fetcher: f.fetcher }),
    );
    fireEvent.click(container.querySelector('.ft-play-btn')!);
    expect(f.calls[0].url).toBe('/api/agents/squz-po/send');
    expect(playKickoffRequest({ ...sample, engaged: true, engaged_agents: ['x'] }).blocked).toBe(true);
  });

  itOracle('T266', 'target-ask Jevons bubble carries a repo context tab; owner bubbles never do', () => {
    const agents = [
      { name: 'jevons', purpose: 'overseer' },
      { name: 'jevons-po', purpose: 'po', workdir: '/Users/x/work/github.com/marcelocantos/jevons' },
      { name: 'jv-t184-card', purpose: 'work', parent: 'jevons-po', target_id: 'T184', workdir: '/Users/x/work/github.com/marcelocantos/jevons' },
    ];
    const ask = 'Needs owner decision on 🎯T184 — accept the card layout?';
    expect(extractTargetIDs(ask)).toEqual(['T184']);
    expect(extractTargetIDs('see t540.3 and 🎯T540.3')).toEqual(['T540.3']);
    expect(looksLikeTargetAsk(ask)).toBe(true);
    const m = chromeModel({ text: ask, role: 'assistant', agents });
    expect(m.show).toBe(true);
    expect(m.repo).toBe('marcelocantos/jevons');
    expect(m.po).toBe('jevons-po');
    // T314: the tab is repo chrome alone — no "· PO" tail, no synthesized speaker.
    expect(m.label).toBe('marcelocantos/jevons');
    expect(m.speakerText).toBe('');
    expect(chromeModel({ text: ask, role: 'assistant', agents, author: 'jv-t184-card' }).label).toBe(SPEAKER_LT + 'jv-t184-card' + SPEAKER_GT + ' marcelocantos/jevons');
    // T306: owner-authored never paints, even with ids, cues and ambient workdir.
    expect(chromeModel({ text: ask, role: 'user', agents, workdir: agents[1].workdir, force: true }).show).toBe(false);
    // Painted path: sealed Jevons bubble → .msg-context-tab inside .msg-has-context-tab.
    const bubble = (kind: 'assistant' | 'user', text: string) =>
      createElement(
        TargetAskContext.Provider,
        { value: { agents, selectedAgent: 'jevons-po' } },
        createElement(ClippedBubble, { index: 0, kind, text, start: 0, sealed: true, when: 1 }),
      );
    const { container } = render(bubble('assistant', ask));
    const tab = container.querySelector<HTMLElement>('.msg.msg-has-context-tab .msg-context-tab')!;
    expect(tab).toBeTruthy();
    expect(tab.dataset.targetId).toBe('T184');
    expect(tab.dataset.repo).toBe('marcelocantos/jevons');
    expect(tab.querySelector('.ctx-context')!.textContent).toBe('marcelocantos/jevons');
    expect(tab.querySelector('.ctx-speaker')).toBeNull();
    const owner = render(bubble('user', ask));
    expect(owner.container.querySelector('.msg-context-tab')).toBeNull();
    const plain = render(bubble('assistant', 'Landed the card; tests green.'));
    expect(plain.container.querySelector('.msg-context-tab')).toBeNull();
  });

  itOracle('T267', 'live target-ask selects the owning PO and highlights the Frontier row', () => {
    const agents = [
      { name: 'jevons', purpose: 'overseer' },
      { name: 'squz-po', purpose: 'po', parent: 'jevons' },
      { name: 'ext-worker', purpose: 'work', parent: 'squz-po', target_id: 'T184' },
    ];
    const plan = planTargetAskFocus({ text: 'Decision packet for 🎯T184 — needs owner.', agents });
    expect(plan).toEqual({ targetId: 'T184', highlightId: 'T184', po: 'squz-po', tab: 'frontier', selectPO: true });
    expect(planTargetAskFocus({ text: '__TARGET_ASK__:T27.2|quillfern-po' })!.po).toBe('quillfern-po');
    expect(planTargetAskFocus({ text: 'Mentions 🎯T184 in passing.' })).toBeNull();
    expect(planTargetAskFocus({ text: 'needs owner on 🎯T999', agents })!.po).toBe('jevons-po');
    // Host hook fires once for the latest sealed live bubble, never during replay.
    const fired: string[] = [];
    const host = { agents, selectedAgent: 'jevons-po', onTargetAsk: (t: string) => fired.push(t) };
    const el = (extra: object) =>
      createElement(
        TargetAskContext.Provider,
        { value: host },
        createElement(ClippedBubble, { index: 0, kind: 'assistant', text: 'needs owner on 🎯T184', start: 0, sealed: true, isLatest: true, ...extra }),
      );
    render(el({ historyReplayActive: true }));
    expect(fired).toEqual([]);
    const live = render(el({ historyReplayActive: false }));
    live.rerender(el({ historyReplayActive: false }));
    expect(fired).toEqual(['needs owner on 🎯T184']);
    // Frontier row emphasis + a11y/data hooks the vanilla journey reads.
    const { container } = render(createElement(FrontierTable, { rows: [sample, { ...sample, id: 'T181', name: 'Other' }], highlightId: '🎯T184' }));
    const hl = container.querySelectorAll('tr.ft-highlight');
    expect(hl.length).toBe(1);
    expect(hl[0].getAttribute('data-target-id')).toBe('T184');
    expect(hl[0].getAttribute('data-frontier-highlight')).toBe('1');
    expect(hl[0].getAttribute('aria-selected')).toBe('true');
  });

  itOracle('T278', 'play kickoff shows spinning submitted chrome immediately', () => {
    const f = fakeFetch();
    const { container } = render(createElement(FrontierTable, { rows: [sample], fetcher: f.fetcher }));
    fireEvent.click(container.querySelector('.ft-play-btn')!);
    const btn = container.querySelector<HTMLButtonElement>('.ft-play-btn')!;
    expect(btn.classList.contains('ft-submitted-btn')).toBe(true);
    expect(btn.disabled).toBe(true);
    expect(btn.querySelector('.ft-spin')).toBeTruthy();
    expect(playChromeSpec({ ...sample, kickoff_submitted: true }).mode).toBe('submitted');
  });

  it('disables play when the kickoff PO is on a plan wall', () => {
    const walled = [{ name: 'jevons-po', purpose: 'po', plan_wall: 'Upgrade your plan to continue' }];
    const spec = playChromeSpec(sample, { agents: walled, selectedAgent: 'jevons-po' });
    expect(spec.disabled).toBe(true);
    expect(spec.title).toBe('Upgrade your plan to continue');
    expect(spec.ariaLabel).toContain('Cannot start 🎯T184');
    const req = playKickoffRequest(sample, { agents: walled, selectedAgent: 'jevons-po' });
    expect(req.blocked).toBe(true);
    if (!req.blocked) return;
    expect(req.reason).toBe('plan_wall');
    const f = fakeFetch();
    const { container } = render(createElement(FrontierTable, {
      rows: [sample],
      agents: walled,
      selectedAgent: 'jevons-po',
      fetcher: f.fetcher,
    }));
    const btn = container.querySelector<HTMLButtonElement>('.ft-play-btn')!;
    expect(btn.disabled).toBe(true);
    fireEvent.click(btn);
    expect(f.calls.length).toBe(0);
  });

  it('disables play when the kickoff PO failed to rehydrate', () => {
    const why = 'broken: acp authenticate cursor_login: cursor acp: connection closed waiting for authenticate';
    const broken = [{ name: 'ge-po', purpose: 'po', running: false, rehydrate: why }];
    const spec = playChromeSpec(sample, { agents: broken, selectedAgent: 'ge-po' });
    expect(spec.disabled).toBe(true);
    expect(spec.title).toBe(why);
    const req = playKickoffRequest(sample, { agents: broken, selectedAgent: 'ge-po' });
    expect(req.blocked).toBe(true);
    if (!req.blocked) return;
    expect(req.reason).toBe('po_unavailable');
    const f = fakeFetch();
    const { container } = render(createElement(FrontierTable, {
      rows: [sample],
      agents: broken,
      selectedAgent: 'ge-po',
      fetcher: f.fetcher,
    }));
    const btn = container.querySelector<HTMLButtonElement>('.ft-play-btn')!;
    expect(btn.disabled).toBe(true);
    fireEvent.click(btn);
    expect(f.calls.length).toBe(0);
    const resumable = playChromeSpec(sample, {
      agents: [{ name: 'ge-po', purpose: 'po', running: false, rehydrate: 'resumable' }],
      selectedAgent: 'ge-po',
    });
    expect(resumable.disabled).toBe(false);
  });

  itOracle('T198', 'engaged rows show Stop, not a bullseye status rewrite', () => {
    const free: FrontierRow = { ...sample, id: 'T181', name: 'Free row' };
    const f = fakeFetch();
    const { container } = render(
      createElement(FrontierTable, { rows: [sample, free], agents: playAgents, fetcher: f.fetcher }),
    );
    const rows = container.querySelectorAll('tr');
    // engaged row sinks below free rows and carries its agents
    expect(rows[0].classList.contains('ft-engaged')).toBe(false);
    expect(rows[1].classList.contains('ft-engaged')).toBe(true);
    expect(rows[1].getAttribute('data-engaged-agents')).toBe('jv-t184-card');
    expect(rows[1].querySelector('.ft-status')!.textContent).toBe(formatStatus('converging'));
    const stop = rows[1].querySelector<HTMLButtonElement>('.ft-stop-btn')!;
    expect(stop.getAttribute('aria-label')).toBe('Stop work on 🎯T184');
    fireEvent.click(stop);
    expect(f.calls[0].url).toBe('/api/agents/engagement/stop');
    expect((f.calls[0].body as { target_id: string }).target_id).toBe('T184');
  });
  itOracle.skip('T208', 'Frontier tab stays selected under background transcript refresh', 'journey is the arbiter (J27 tab-stick)');
  itOracle('T83.1', 'owner can copy Mermaid source and image from the graph tab', () => {
    const { container } = render(createElement(MermaidVizPanel, { open: true, onClose: () => {}, graphNonce: 0 }));
    expect(container.querySelector('#mvp-copy-source')).toBeTruthy();
    expect(container.querySelector('#mvp-copy-image')).toBeTruthy();
    expect(imageCopyPlan({ writeText: true, write: true, multiType: true }).mode).toBe('multi');
    expect(imageCopyPlan({ writeText: true, write: true, multiType: false }).mode).toBe('image');
    expect(imageCopyPlan({ writeText: true, write: false, multiType: false }).mode).toBe('text-fallback');
    expect(copyImageStatus('multi')).toBe('Image + source copied');
  });
  itOracle('T168', 'Frontier tab loads frontier data without HTTP 404', () => {
    expect(FRONTIER_API_PATH).toBe('/api/frontier');
    const app = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '../../App.tsx'),
      'utf8',
    );
    expect(app).toMatch(/useSeatFrontier\(frontierCwd\)/);
    const loader = readFileSync(join(dirname(fileURLToPath(import.meta.url)), '../../frontier/useSeatFrontier.ts'), 'utf8');
    expect(loader).toMatch(/fetch\('\/api\/frontier'/);
    expect(loader).toMatch(/readyFrontierRows/);
    expect(loader).toMatch(/toFrontierRows/);
    expect(app).not.toMatch(/id: t\.id \|\| ''/);
    expect(toFrontierRows({ targets: [{ id: 'T168', name: 'x', status: 'identified', acceptance: ['wired'] }] })[0].acceptance).toEqual([
      'wired',
    ]);
  });
});
