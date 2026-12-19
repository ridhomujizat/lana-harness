import type { ReactNode } from "react";
import type { PathLinker } from "../lib/markdown";
import { agentFaceColors, type FaceRef } from "./presence";

/* Keep the original string for editing, copying and sending. Only decorate
   handles that resolve to this room's roster. Markdown skips links and code. */
export function groupMentions(members: string[], faces: Record<string, FaceRef>) {
  const handles = new Map<string, string>();
  for (const member of members) {
    const label = faces[member]?.label?.replace(/\s+/g, "");
    if (label) handles.set(label.toLowerCase(), member);
  }
  for (const member of members) handles.set(member.toLowerCase(), member);

  const match: PathLinker["match"] = (source) => {
    const ranges = [];
    for (const token of source.matchAll(/(?<![\w-])@([a-z][a-z0-9_-]*)/gi)) {
      const handle = token[1]!.toLowerCase();
      const name = handles.get(handle) || members.find((id) => id.startsWith(handle + "-"));
      if (name) ranges.push({ start: token.index, end: token.index + token[0].length, text: name });
    }
    return ranges;
  };
  const render: PathLinker["render"] = (name, content, key) => {
    const { fg, bg } = agentFaceColors(faces[name]?.color);
    return <span key={key} className="gc-tag" style={{ color: fg, backgroundColor: bg }}>{content}</span>;
  };

  function format(text: string, draft = false): ReactNode {
    const parts: ReactNode[] = [];
    let start = 0;
    const command = draft && /^\/(?:new|discuss|mention|compact)(?=\s|$)/i.exec(text);
    if (command) {
      parts.push(<span key="cmd" className="gc-tag gc-command-tag">{command[0]}</span>);
      start = command[0].length;
    }
    for (const range of match(text)) {
      parts.push(text.slice(start, range.start));
      parts.push(render(range.text, text.slice(range.start, range.end), String(range.start)));
      start = range.end;
    }
    if (!parts.length) return text;
    parts.push(text.slice(start));
    return parts;
  }

  return { format, match, render, code: () => null };
}
