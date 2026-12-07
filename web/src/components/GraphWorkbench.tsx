import { useEffect, useMemo, useRef, useState } from 'react';
import { Button, Empty, Tooltip } from 'antd';
import { LeftOutlined, RightOutlined } from '@ant-design/icons';
import type { ReportRef, RunReport } from '../api';
import { candidateRefs } from '../reportFields';
import { GraphCanvas, type GraphEdgeSpec } from './GraphCanvas';
import { GraphFileTree, type GraphFileSpec } from './GraphFileTree';
import { GraphDetail } from './GraphDetail';
import type { CodeInspectionTarget } from './ReportView';

// GraphWorkbench 图谱模式：同一份持久报告的并列视图。候选在右列、
// 文件在左列，连边表达"候选引用了哪些文件的哪些区间"。所有交互只读
// 已保存数据；证据原文按需懒加载（唯一网络请求）。
export function GraphWorkbench({ scanId, report, onInspectTarget }: {
  scanId: string;
  report: RunReport;
  onInspectTarget?: (target: CodeInspectionTarget) => void;
}) {
  const rep = report.run.report!;
  const [selectedCandidate, setSelectedCandidate] = useState<number | null>(null);
  const [selectedFile, setSelectedFile] = useState<string | null>(null);
  const [activeRef, setActiveRef] = useState<ReportRef | null>(null);
  const [focusFile, setFocusFile] = useState<{ path: string; nonce: number } | null>(null);
  const [leftOpen, setLeftOpen] = useState(true);
  const [rightOpen, setRightOpen] = useState(true);
  const rootRef = useRef<HTMLDivElement>(null);
  // 两侧面板默认随可用宽度开合：窄画布下先让出空间给节点图，用户手动切换后不再自动调整。
  const [leftTouched, setLeftTouched] = useState(false);
  const [rightTouched, setRightTouched] = useState(false);
  useEffect(() => {
    const element = rootRef.current;
    if (!element) return;
    const apply = (width: number) => {
      // 两侧面板合计 620px，画布至少留 360px 才展开文件面板、至少 420px 才展开详情面板。
      if (!leftTouched) setLeftOpen(width >= 620);
      if (!rightTouched) setRightOpen(width >= 1040);
    };
    apply(element.clientWidth);
    const observer = new ResizeObserver((entries) => apply(entries[0].contentRect.width));
    observer.observe(element);
    return () => observer.disconnect();
  }, [leftTouched, rightTouched]);

  // coverage.files → 文件规格；旧报告（只有 files_read 概要）回退为
  // 无行数、无读取状态的文件名清单。
  const files = useMemo<GraphFileSpec[]>(() => {
    if (rep.coverage.files && rep.coverage.files.length > 0) {
      return rep.coverage.files.map((file) => ({
        path: file.path,
        state: file.role === 'denied'
          ? 'denied'
          : file.unread_reason ? 'unread' : file.partial ? 'partial' : 'full',
        readLines: file.read_lines,
        totalLines: file.total_lines,
        candidateCount: 0,
        ranges: file.ranges,
      }));
    }
    return (rep.coverage.files_read ?? []).map((path) => ({
      path,
      state: 'unknown' as const,
      readLines: 0,
      totalLines: 0,
      candidateCount: 0,
      ranges: [],
    }));
  }, [rep]);

  // 候选 → 引用文件的连边；refs 缺失时回退到候选主位置。
  const edges = useMemo<GraphEdgeSpec[]>(() => {
    const list: GraphEdgeSpec[] = [];
    rep.candidates.forEach((candidate, index) => {
      for (const ref of candidateRefs(candidate)) {
        list.push({ candIndex: index, filePath: ref.path, hasEvidence: Boolean(ref.evidence_id) });
      }
    });
    return list;
  }, [rep]);

  const { countedFiles, relatedPaths } = useMemo(() => {
    const counts = new Map<string, number>();
    const related = new Set<string>();
    for (const edge of edges) {
      counts.set(edge.filePath, (counts.get(edge.filePath) ?? 0) + 1);
      related.add(edge.filePath);
    }
    return {
      countedFiles: files.map((file) => ({ ...file, candidateCount: counts.get(file.path) ?? 0 })),
      relatedPaths: related,
    };
  }, [files, edges]);

  const candidate = selectedCandidate != null ? rep.candidates[selectedCandidate] : null;

  const handleSelectCandidate = (index: number | null) => {
    setSelectedCandidate(index);
    setSelectedFile(null);
    setActiveRef(null);
  };

  const handleSelectFile = (path: string | null) => {
    setSelectedFile(path);
    setSelectedCandidate(null);
  };

  const handleTreeSelect = (path: string) => {
    setSelectedFile(path);
    setSelectedCandidate(null);
    setFocusFile((current) => ({ path, nonce: (current?.nonce ?? 0) + 1 }));
  };

  return (
    <div className="ms-graph" ref={rootRef}>
      <div className={`ms-graph-side ms-graph-side--left${leftOpen ? '' : ' ms-graph-side--closed'}`}>
        <GraphFileTree
          files={countedFiles}
          relatedPaths={relatedPaths}
          selectedFile={selectedFile}
          onSelect={handleTreeSelect}
        />
      </div>
      <div className="ms-graph-main">
        {rep.candidates.length === 0 ? (
          <div className="ms-graph-empty">
            <Empty description="本次运行没有产出候选，图谱没有可展示的节点。" />
            <p className="ms-chat-meta">切换上方「清单」查看覆盖明细与未决项。</p>
          </div>
        ) : (
          <GraphCanvas
            files={countedFiles}
            candidates={rep.candidates}
            edges={edges}
            selectedCandidate={selectedCandidate}
            selectedFile={selectedFile}
            focusFile={focusFile}
            onSelectCandidate={handleSelectCandidate}
            onSelectFile={handleSelectFile}
          />
        )}
        <div className="ms-graph-toggles">
          <Tooltip title={leftOpen ? '收起文件面板' : '展开文件面板'} placement="right">
            <Button
              type="text"
              size="small"
              icon={leftOpen ? <LeftOutlined /> : <RightOutlined />}
              onClick={() => {
                setLeftTouched(true);
                setLeftOpen((open) => !open);
              }}
              aria-label={leftOpen ? '收起文件面板' : '展开文件面板'}
            />
          </Tooltip>
          <Tooltip title={rightOpen ? '收起详情面板' : '展开详情面板'} placement="right">
            <Button
              type="text"
              size="small"
              icon={rightOpen ? <RightOutlined /> : <LeftOutlined />}
              onClick={() => {
                setRightTouched(true);
                setRightOpen((open) => !open);
              }}
              aria-label={rightOpen ? '收起详情面板' : '展开详情面板'}
            />
          </Tooltip>
        </div>
      </div>
      <div className={`ms-graph-side ms-graph-side--right${rightOpen ? '' : ' ms-graph-side--closed'}`}>
        <GraphDetail
          scanId={scanId}
          runId={report.run.id}
          candidate={candidate}
          activeRef={activeRef}
          onRefSelect={setActiveRef}
          onInspectTarget={onInspectTarget}
        />
      </div>
    </div>
  );
}
