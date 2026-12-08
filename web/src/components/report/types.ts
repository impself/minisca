import type { EvidenceDetail, ReportRef } from '../../api';

export type CodeAnchorKind = 'primary' | 'trace' | 'verifier' | 'arbiter';

export interface CodeAnchor {
  kind: CodeAnchorKind;
  label: string;
  start: number;
  end: number;
}

export interface CodeInspectionTarget {
  path: string;
  start?: number;
  end?: number;
  evidenceId?: string;
  evidenceDetail?: EvidenceDetail;
  reference?: ReportRef;
  anchors?: CodeAnchor[];
  initialView?: 'evidence' | 'full';
}
