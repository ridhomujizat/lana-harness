import type { CSSProperties } from "react";

/* Quiet Lucide-style outline file and folder icons matched to Lana's Gr8r
   design system: 24x24 viewBox, 1.75px rounded strokes, and Lana's own CSS
   semantic colour tokens so light and dark themes stay calm and cohesive. */

export interface FileIconProps {
  name: string;
  size?: number;
  className?: string;
}

export interface FolderIconProps {
  name: string;
  open?: boolean;
  size?: number;
  className?: string;
}

type GlyphKind =
  | "code"
  | "react"
  | "braces"
  | "terminal"
  | "html"
  | "hash"
  | "git"
  | "container"
  | "snowflake"
  | "sliders"
  | "database"
  | "lock"
  | "key"
  | "markdown"
  | "text"
  | "table"
  | "slides"
  | "pdf"
  | "pen"
  | "svg"
  | "image"
  | "video"
  | "audio"
  | "font"
  | "archive"
  | "package"
  | "default";

interface GlyphSpec {
  kind: GlyphKind;
  color: string;
}

const EXACT_FILES: Record<string, GlyphSpec> = {
  "go.mod": { kind: "package", color: "var(--teal)" },
  "go.sum": { kind: "lock", color: "var(--text-3)" },
  "go.work": { kind: "package", color: "var(--teal)" },
  "go.work.sum": { kind: "lock", color: "var(--text-3)" },
  "package.json": { kind: "package", color: "var(--green)" },
  "package-lock.json": { kind: "lock", color: "var(--text-3)" },
  "pnpm-lock.yaml": { kind: "lock", color: "var(--amber)" },
  "yarn.lock": { kind: "lock", color: "var(--blue)" },
  "bun.lockb": { kind: "lock", color: "var(--text-3)" },
  "bun.lock": { kind: "lock", color: "var(--text-3)" },
  "cargo.lock": { kind: "lock", color: "var(--text-3)" },
  "uv.lock": { kind: "lock", color: "var(--text-3)" },
  "poetry.lock": { kind: "lock", color: "var(--text-3)" },
  "flake.lock": { kind: "lock", color: "var(--blue)" },
  "flake.nix": { kind: "snowflake", color: "var(--blue)" },
  ".gitignore": { kind: "git", color: "var(--orange)" },
  ".gitattributes": { kind: "git", color: "var(--orange)" },
  ".gitmodules": { kind: "git", color: "var(--orange)" },
  ".gitconfig": { kind: "git", color: "var(--orange)" },
  dockerfile: { kind: "container", color: "var(--blue)" },
  ".dockerignore": { kind: "container", color: "var(--blue)" },
  "compose.yml": { kind: "container", color: "var(--blue)" },
  "compose.yaml": { kind: "container", color: "var(--blue)" },
  "docker-compose.yml": { kind: "container", color: "var(--blue)" },
  "docker-compose.yaml": { kind: "container", color: "var(--blue)" },
  makefile: { kind: "terminal", color: "var(--orange)" },
  "cmakelists.txt": { kind: "sliders", color: "var(--orange)" },
  license: { kind: "text", color: "var(--amber)" },
  copying: { kind: "text", color: "var(--amber)" },
  ".env": { kind: "key", color: "var(--amber)" },
  ".eslintrc": { kind: "sliders", color: "var(--violet)" },
  ".prettierrc": { kind: "sliders", color: "var(--amber)" },
  "tsconfig.json": { kind: "braces", color: "var(--blue)" },
};

const EXT_FILES: Record<string, GlyphSpec> = {
  // Backend & systems
  go: { kind: "code", color: "var(--teal)" },
  rs: { kind: "code", color: "var(--orange)" },
  py: { kind: "code", color: "var(--blue)" },
  pyi: { kind: "code", color: "var(--blue)" },
  ipynb: { kind: "code", color: "var(--orange)" },
  rb: { kind: "code", color: "var(--red)" },
  java: { kind: "code", color: "var(--orange)" },
  kt: { kind: "code", color: "var(--violet)" },
  kts: { kind: "code", color: "var(--violet)" },
  swift: { kind: "code", color: "var(--orange)" },
  c: { kind: "code", color: "var(--blue)" },
  h: { kind: "code", color: "var(--violet)" },
  cpp: { kind: "code", color: "var(--blue)" },
  cc: { kind: "code", color: "var(--blue)" },
  cxx: { kind: "code", color: "var(--blue)" },
  hpp: { kind: "code", color: "var(--violet)" },
  cs: { kind: "code", color: "var(--violet)" },
  php: { kind: "code", color: "var(--violet)" },
  lua: { kind: "code", color: "var(--blue)" },
  zig: { kind: "code", color: "var(--amber)" },
  nix: { kind: "snowflake", color: "var(--blue)" },

  // Web & UI
  ts: { kind: "code", color: "var(--blue)" },
  mts: { kind: "code", color: "var(--blue)" },
  cts: { kind: "code", color: "var(--blue)" },
  tsx: { kind: "react", color: "var(--teal)" },
  jsx: { kind: "react", color: "var(--amber)" },
  js: { kind: "code", color: "var(--amber)" },
  mjs: { kind: "code", color: "var(--amber)" },
  cjs: { kind: "code", color: "var(--amber)" },
  vue: { kind: "code", color: "var(--green)" },
  svelte: { kind: "code", color: "var(--orange)" },
  html: { kind: "html", color: "var(--orange)" },
  htm: { kind: "html", color: "var(--orange)" },
  css: { kind: "hash", color: "var(--blue)" },
  scss: { kind: "hash", color: "var(--rose)" },
  sass: { kind: "hash", color: "var(--rose)" },
  less: { kind: "hash", color: "var(--violet)" },
  graphql: { kind: "code", color: "var(--rose)" },
  gql: { kind: "code", color: "var(--rose)" },
  prisma: { kind: "database", color: "var(--teal)" },
  proto: { kind: "code", color: "var(--blue)" },

  // Data, config & scripts
  json: { kind: "braces", color: "var(--amber)" },
  jsonc: { kind: "braces", color: "var(--amber)" },
  jsonl: { kind: "braces", color: "var(--amber)" },
  yaml: { kind: "sliders", color: "var(--rose)" },
  yml: { kind: "sliders", color: "var(--rose)" },
  toml: { kind: "sliders", color: "var(--text-2)" },
  ini: { kind: "sliders", color: "var(--text-3)" },
  conf: { kind: "sliders", color: "var(--text-3)" },
  cfg: { kind: "sliders", color: "var(--text-3)" },
  xml: { kind: "html", color: "var(--orange)" },
  plist: { kind: "html", color: "var(--orange)" },
  sql: { kind: "database", color: "var(--amber)" },
  sqlite: { kind: "database", color: "var(--amber)" },
  db: { kind: "database", color: "var(--amber)" },
  sh: { kind: "terminal", color: "var(--green)" },
  bash: { kind: "terminal", color: "var(--green)" },
  zsh: { kind: "terminal", color: "var(--green)" },
  fish: { kind: "terminal", color: "var(--green)" },
  ps1: { kind: "terminal", color: "var(--blue)" },
  lock: { kind: "lock", color: "var(--text-3)" },
  env: { kind: "key", color: "var(--amber)" },

  // Docs & text
  md: { kind: "markdown", color: "var(--blue)" },
  mdx: { kind: "markdown", color: "var(--violet)" },
  markdown: { kind: "markdown", color: "var(--blue)" },
  txt: { kind: "text", color: "var(--text-3)" },
  log: { kind: "text", color: "var(--text-3)" },
  csv: { kind: "table", color: "var(--green)" },
  tsv: { kind: "table", color: "var(--green)" },
  xlsx: { kind: "table", color: "var(--green)" },
  xlsm: { kind: "table", color: "var(--green)" },
  xls: { kind: "table", color: "var(--green)" },
  doc: { kind: "text", color: "var(--blue)" },
  docx: { kind: "text", color: "var(--blue)" },
  rtf: { kind: "text", color: "var(--blue)" },
  pptx: { kind: "slides", color: "var(--orange)" },
  pptm: { kind: "slides", color: "var(--orange)" },
  ppt: { kind: "slides", color: "var(--orange)" },
  pdf: { kind: "pdf", color: "var(--red)" },
  patch: { kind: "git", color: "var(--amber)" },
  diff: { kind: "git", color: "var(--amber)" },

  // Design & media
  figcraft: { kind: "pen", color: "var(--violet)" },
  svg: { kind: "svg", color: "var(--orange)" },
  png: { kind: "image", color: "var(--violet)" },
  jpg: { kind: "image", color: "var(--violet)" },
  jpeg: { kind: "image", color: "var(--violet)" },
  webp: { kind: "image", color: "var(--violet)" },
  gif: { kind: "image", color: "var(--violet)" },
  ico: { kind: "image", color: "var(--violet)" },
  bmp: { kind: "image", color: "var(--violet)" },
  avif: { kind: "image", color: "var(--violet)" },
  heic: { kind: "image", color: "var(--violet)" },
  tiff: { kind: "image", color: "var(--violet)" },
  mp4: { kind: "video", color: "var(--rose)" },
  mov: { kind: "video", color: "var(--rose)" },
  webm: { kind: "video", color: "var(--rose)" },
  mkv: { kind: "video", color: "var(--rose)" },
  avi: { kind: "video", color: "var(--rose)" },
  mp3: { kind: "audio", color: "var(--teal)" },
  wav: { kind: "audio", color: "var(--teal)" },
  ogg: { kind: "audio", color: "var(--teal)" },
  m4a: { kind: "audio", color: "var(--teal)" },
  flac: { kind: "audio", color: "var(--teal)" },
  aac: { kind: "audio", color: "var(--teal)" },
  woff: { kind: "font", color: "var(--violet)" },
  woff2: { kind: "font", color: "var(--violet)" },
  ttf: { kind: "font", color: "var(--violet)" },
  otf: { kind: "font", color: "var(--violet)" },
  eot: { kind: "font", color: "var(--violet)" },

  // Archives
  zip: { kind: "archive", color: "var(--amber)" },
  tar: { kind: "archive", color: "var(--amber)" },
  gz: { kind: "archive", color: "var(--amber)" },
  tgz: { kind: "archive", color: "var(--amber)" },
  bz2: { kind: "archive", color: "var(--amber)" },
  xz: { kind: "archive", color: "var(--amber)" },
  "7z": { kind: "archive", color: "var(--amber)" },
  rar: { kind: "archive", color: "var(--amber)" },
};

const DEFAULT_FILE: GlyphSpec = { kind: "default", color: "var(--text-4)" };

const FOLDER_COLORS: Record<string, string> = {
  ".git": "var(--orange)",
  ".github": "var(--violet)",
  ".agents": "var(--violet)",
  ".claude": "var(--amber)",
  ".vscode": "var(--blue)",
  ".idea": "var(--violet)",
  ".mygo": "var(--teal)",
  src: "var(--blue)",
  cmd: "var(--blue)",
  core: "var(--blue)",
  internal: "var(--blue)",
  pkg: "var(--blue)",
  lib: "var(--blue)",
  app: "var(--blue)",
  apps: "var(--blue)",
  api: "var(--blue)",
  server: "var(--blue)",
  web: "var(--teal)",
  ui: "var(--teal)",
  views: "var(--teal)",
  components: "var(--teal)",
  styles: "var(--rose)",
  public: "var(--teal)",
  static: "var(--teal)",
  assets: "var(--teal)",
  resources: "var(--teal)",
  attachments: "var(--teal)",
  design: "var(--violet)",
  icons: "var(--violet)",
  test: "var(--green)",
  tests: "var(--green)",
  __tests__: "var(--green)",
  e2e: "var(--green)",
  spec: "var(--green)",
  specs: "var(--green)",
  docs: "var(--blue)",
  doc: "var(--blue)",
  notes: "var(--blue)",
  build: "var(--amber)",
  dist: "var(--amber)",
  out: "var(--amber)",
  target: "var(--amber)",
  bin: "var(--amber)",
  config: "var(--text-2)",
  scripts: "var(--green)",
  node_modules: "var(--text-4)",
  vendor: "var(--text-4)",
  backups: "var(--text-4)",
  tmp: "var(--text-4)",
};

const DEFAULT_FOLDER_COLOR = "var(--text-3)";

function baseFileName(path: string): string {
  const slash = path.lastIndexOf("/");
  return (slash >= 0 ? path.slice(slash + 1) : path).toLowerCase();
}

function fileSpec(path: string): GlyphSpec {
  const base = baseFileName(path);
  const exact = EXACT_FILES[base];
  if (exact) return exact;
  if (base.startsWith(".env.")) return { kind: "key", color: "var(--amber)" };
  if (base.startsWith("dockerfile.")) return { kind: "container", color: "var(--blue)" };
  if (base.startsWith("docker-compose.") || base.startsWith("compose.")) {
    return { kind: "container", color: "var(--blue)" };
  }
  if (base.startsWith("license")) return { kind: "text", color: "var(--amber)" };
  if (base.startsWith("tsconfig.") && base.endsWith(".json")) {
    return { kind: "braces", color: "var(--blue)" };
  }
  if (base.startsWith("vite.config.")) {
    return { kind: "sliders", color: "var(--violet)" };
  }
  const dot = base.lastIndexOf(".");
  if (dot > 0) {
    const ext = base.slice(dot + 1);
    const byExt = EXT_FILES[ext];
    if (byExt) return byExt;
  }
  return DEFAULT_FILE;
}

export function folderColor(path: string): string {
  const first = baseFileName(path).split("/")[0] ?? "";
  return FOLDER_COLORS[first] ?? DEFAULT_FOLDER_COLOR;
}

function renderGlyph(kind: GlyphKind) {
  switch (kind) {
    case "code":
      return (
        <>
          <path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" />
          <path d="M14 2v4a2 2 0 0 0 2 2h4" />
          <path d="m10 12.5-2 2 2 2" />
          <path d="m14 12.5 2 2-2 2" />
        </>
      );
    case "react":
      return (
        <>
          <ellipse cx="12" cy="12" rx="9" ry="3.7" />
          <ellipse cx="12" cy="12" rx="9" ry="3.7" transform="rotate(60 12 12)" />
          <ellipse cx="12" cy="12" rx="9" ry="3.7" transform="rotate(120 12 12)" />
          <circle cx="12" cy="12" r="1.4" fill="currentColor" stroke="none" />
        </>
      );
    case "braces":
      return (
        <>
          <path d="M8 3H7a2 2 0 0 0-2 2v5a2 2 0 0 1-2 2 2 2 0 0 1 2 2v5c0 1.1.9 2 2 2h1" />
          <path d="M16 21h1a2 2 0 0 0 2-2v-5c0-1.1.9-2 2-2a2 2 0 0 1-2-2V5a2 2 0 0 0-2-2h-1" />
        </>
      );
    case "terminal":
      return (
        <>
          <polyline points="4 17 10 11 4 5" />
          <line x1="12" x2="20" y1="19" y2="19" />
        </>
      );
    case "html":
      return (
        <>
          <polyline points="16 18 22 12 16 6" />
          <polyline points="8 6 2 12 8 18" />
          <line x1="14.5" x2="9.5" y1="4" y2="20" />
        </>
      );
    case "hash":
      return (
        <>
          <line x1="4" x2="20" y1="9" y2="9" />
          <line x1="4" x2="20" y1="15" y2="15" />
          <line x1="10" x2="8" y1="3" y2="21" />
          <line x1="16" x2="14" y1="3" y2="21" />
        </>
      );
    case "git":
      return (
        <>
          <line x1="6" x2="6" y1="3" y2="15" />
          <circle cx="18" cy="6" r="3" />
          <circle cx="6" cy="18" r="3" />
          <path d="M18 9a9 9 0 0 1-9 9" />
        </>
      );
    case "container":
      return (
        <>
          <path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z" />
          <path d="m3.3 7 8.7 5 8.7-5" />
          <path d="M12 22V12" />
        </>
      );
    case "snowflake":
      return (
        <>
          <line x1="2" x2="22" y1="12" y2="12" />
          <line x1="12" x2="12" y1="2" y2="22" />
          <path d="m20 16-4-4 4-4" />
          <path d="m4 8 4 4-4 4" />
          <path d="m16 4-4 4-4-4" />
          <path d="m8 20 4-4 4 4" />
        </>
      );
    case "sliders":
      return (
        <>
          <line x1="21" x2="14" y1="6" y2="6" />
          <line x1="10" x2="3" y1="6" y2="6" />
          <line x1="21" x2="12" y1="12" y2="12" />
          <line x1="8" x2="3" y1="12" y2="12" />
          <line x1="21" x2="16" y1="18" y2="18" />
          <line x1="12" x2="3" y1="18" y2="18" />
          <circle cx="12" cy="6" r="2" />
          <circle cx="10" cy="12" r="2" />
          <circle cx="14" cy="18" r="2" />
        </>
      );
    case "database":
      return (
        <>
          <ellipse cx="12" cy="5" rx="9" ry="3" />
          <path d="M3 5v14a9 3 0 0 0 18 0V5" />
          <path d="M3 12a9 3 0 0 0 18 0" />
        </>
      );
    case "lock":
      return (
        <>
          <rect width="18" height="11" x="3" y="11" rx="2" ry="2" />
          <path d="M7 11V7a5 5 0 0 1 10 0v4" />
        </>
      );
    case "key":
      return (
        <>
          <circle cx="7.5" cy="15.5" r="5.5" />
          <path d="m21 2-9.6 9.6" />
          <path d="m15.5 7.5 3 3L22 7l-3-3" />
        </>
      );
    case "markdown":
      return (
        <>
          <path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" />
          <path d="M14 2v4a2 2 0 0 0 2 2h4" />
          <path d="M8 17v-5l2 2.5 2-2.5v5" />
          <path d="M16 12v5" />
          <path d="m14.2 15.2 1.8 1.8 1.8-1.8" />
        </>
      );
    case "text":
      return (
        <>
          <path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" />
          <path d="M14 2v4a2 2 0 0 0 2 2h4" />
          <path d="M8 13h8" />
          <path d="M8 17h5" />
        </>
      );
    case "pdf":
      return (
        <>
          <path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" fill="currentColor" fillOpacity="0.08" />
          <path d="M14 2v4a2 2 0 0 0 2 2h4" />
          <path d="M8 13h8" />
          <path d="M8 17h6" />
        </>
      );
    case "table":
      return (
        <>
          <rect width="18" height="18" x="3" y="3" rx="2" />
          <path d="M3 9h18" />
          <path d="M3 15h18" />
          <path d="M9 3v18" />
        </>
      );
    case "slides":
      return (
        <>
          <path d="M2 3h20" />
          <path d="M21 3v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V3" />
          <path d="m7 21 5-5 5 5" />
        </>
      );
    case "pen":
      return (
        <>
          <path d="M15.707 21.293a1 1 0 0 1-1.414 0l-1.586-1.586a1 1 0 0 1 0-1.414l5.586-5.586a1 1 0 0 1 1.414 0l1.586 1.586a1 1 0 0 1 0 1.414z" />
          <path d="m18 13-1.375-6.874a1 1 0 0 0-.746-.776L3.235 2.028a1 1 0 0 0-1.207 1.207L5.35 15.879a1 1 0 0 0 .776.746L13 18" />
          <circle cx="11" cy="11" r="2" />
        </>
      );
    case "svg":
      return (
        <>
          <path d="M12 3 4 19h16Z" />
          <circle cx="12" cy="3" r="1.5" fill="currentColor" stroke="none" />
          <circle cx="4" cy="19" r="1.5" fill="currentColor" stroke="none" />
          <circle cx="20" cy="19" r="1.5" fill="currentColor" stroke="none" />
        </>
      );
    case "image":
      return (
        <>
          <rect width="18" height="18" x="3" y="3" rx="2" ry="2" />
          <circle cx="9" cy="9" r="2" />
          <path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21" />
        </>
      );
    case "video":
      return (
        <>
          <rect width="20" height="16" x="2" y="4" rx="2" />
          <polygon points="10 9 15 12 10 15 10 9" fill="currentColor" fillOpacity="0.16" />
        </>
      );
    case "audio":
      return (
        <>
          <path d="M9 18V5l12-2v13" />
          <circle cx="6" cy="18" r="3" />
          <circle cx="18" cy="16" r="3" />
        </>
      );
    case "font":
      return (
        <>
          <polyline points="4 7 4 4 20 4 20 7" />
          <line x1="9" x2="15" y1="20" y2="20" />
          <line x1="12" x2="12" y1="4" y2="20" />
        </>
      );
    case "archive":
      return (
        <>
          <rect width="20" height="5" x="2" y="3" rx="1" />
          <path d="M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8" />
          <path d="M10 12h4" />
        </>
      );
    case "package":
      return (
        <>
          <path d="M11 21.73a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73z" />
          <path d="M12 22V12" />
          <path d="m3.3 7 8.7 5 8.7-5" />
          <path d="m7.5 4.27 9 5.15" />
        </>
      );
    default:
      return (
        <>
          <path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" />
          <path d="M14 2v4a2 2 0 0 0 2 2h4" />
        </>
      );
  }
}

export function FileIcon({ name, size = 14, className }: FileIconProps) {
  const spec = fileSpec(name);
  const style: CSSProperties = { width: size, height: size, color: spec.color };
  return (
    <svg
      className={className ? "fi " + className : "fi"}
      style={style}
      viewBox="0 0 24 24"
      width={size}
      height={size}
      fill="none"
      stroke="currentColor"
      strokeWidth={1.75}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {renderGlyph(spec.kind)}
    </svg>
  );
}

export function FolderIcon({ name, open = false, size = 14, className }: FolderIconProps) {
  const color = folderColor(name);
  const style: CSSProperties = { width: size, height: size, color };
  return (
    <svg
      className={className ? "fi fi-folder " + className : "fi fi-folder"}
      style={style}
      viewBox="0 0 24 24"
      width={size}
      height={size}
      fill="none"
      stroke="currentColor"
      strokeWidth={1.75}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {open ? (
        <path
          d="m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2"
          fill="currentColor"
          fillOpacity="0.1"
        />
      ) : (
        <path
          d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"
          fill="currentColor"
          fillOpacity="0.08"
        />
      )}
    </svg>
  );
}
