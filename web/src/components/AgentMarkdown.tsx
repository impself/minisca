import Markdown, { type Components } from 'react-markdown';
import remarkGfm from 'remark-gfm';

const components: Components = {
  a: ({ href, children }) => {
    if (href?.startsWith('#')) return <a href={href}>{children}</a>;
    if (!href || !/^https?:\/\//i.test(href)) return children;
    return (
      <a href={href} target="_blank" rel="noopener noreferrer" title="在新标签页打开外部链接">
        {children}<span aria-hidden="true"> ↗</span>
      </a>
    );
  },
  img: ({ alt }) => alt ?? null,
  table: ({ children }) => (
    <div className="ms-agent-markdown-table">
      <table>{children}</table>
    </div>
  ),
};

interface AgentMarkdownProps {
  content: string;
  streaming?: boolean;
}

export function AgentMarkdown({ content, streaming = false }: AgentMarkdownProps) {
  return (
    <div className="ms-agent-markdown">
      <Markdown skipHtml remarkPlugins={[remarkGfm]} components={components}>
        {content}
      </Markdown>
      {streaming && <span className="ms-stream-cursor" aria-hidden="true" />}
    </div>
  );
}
