import { quickstart, recipes } from '../lib/agent-docs';
export const GET = () => new Response(quickstart + '\n# Framework repository tasks\n\n' + recipes + '\n');
