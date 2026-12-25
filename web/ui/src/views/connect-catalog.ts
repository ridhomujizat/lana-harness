import type { McpDefinition } from "../api/mcp";

/* The connections Lana offers ready to use. Each one works with the MCP client
   of the daemon: no key, or one key in a header. A service that needs its own
   OAuth sign-in does not belong here. */
export interface CatalogEntry {
  /* Also the server name in config.toml. */
  id: string;
  name: string;
  description: string;
  definition: McpDefinition;
  token?: { header: string; label: string; hint: string; url: string };
}

export const CATALOG: CatalogEntry[] = [
  {
    id: "github",
    name: "GitHub",
    description: "Repositories, issues and pull requests",
    definition: { type: "url", url: "https://api.githubcopilot.com/mcp/" },
    token: {
      header: "Authorization",
      label: "Personal access token",
      hint: "Give the token only the repositories and rights your agents need.",
      url: "https://github.com/settings/personal-access-tokens",
    },
  },
  {
    id: "playwright",
    name: "Playwright",
    description: "Open and use web pages. Needs Node.js",
    definition: { type: "command", command: "npx", args: ["-y", "@playwright/mcp@latest"] },
  },
  {
    id: "context7",
    name: "Context7",
    description: "Current docs of libraries and frameworks",
    definition: { type: "url", url: "https://mcp.context7.com/mcp" },
  },
  {
    id: "deepwiki",
    name: "DeepWiki",
    description: "Ask about any public GitHub repository",
    definition: { type: "url", url: "https://mcp.deepwiki.com/mcp" },
  },
  {
    id: "huggingface",
    name: "Hugging Face",
    description: "Models, datasets, papers and Spaces",
    definition: { type: "url", url: "https://huggingface.co/mcp" },
  },
];
