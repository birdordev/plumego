import { apiIndex } from '../../lib/agent-docs';
export const GET = () => Response.json(apiIndex());
