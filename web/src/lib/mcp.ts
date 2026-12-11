// Connection state shared by the MCP panel views.

import type { McpProbe } from './api';

type IconName = 'check' | 'alert' | 'cross';

/**
 * Connection state shown beside the server
 * @param {McpProbe | undefined} probe - server's answer, undefined while it is asked
 * @returns {{ label: string; tone: string; icon?: IconName }} - label, its class and icon
 */
export function stateOf(probe: McpProbe | undefined): { label: string; tone: string; icon?: IconName } {
  if (!probe) return { label: 'Vérification...', tone: 'muted' };
  if (probe.login) return { label: 'Connexion requise', tone: 'state-warning', icon: 'alert' };
  if (probe.error) return { label: 'Injoignable', tone: 'state-critical', icon: 'cross' };
  return { label: 'Connecté', tone: 'state-good', icon: 'check' };
}
