import type { APIRoute } from 'astro';
import { intro } from '../lib/agent-docs';

export const GET: APIRoute = ({ site }) => new Response(intro + '\n## Resources\n\n' + [
  ['Build, test and upgrade a standalone application', '/agents/quickstart.md'],
  ['Stable API symbol index for this checkout', '/agents/api-index.json'],
  ['Full tutorial and framework task routing', '/llms-full.txt'],
  ['Examples', '/examples/'],
].map(([label, path]) => '- [' + label + '](' + new URL(path, site) + ')').join('\n') + '\n');
