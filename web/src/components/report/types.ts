import type { EvidenceDetail, ReportRef } from '../../api';

export interface CodeInspectionTarget {
  path: string;
  start?: number;
  end?: number;
  evidenceId?: string;
  evidenceDetail?: EvidenceDetail;
  reference?: ReportRef;
}
