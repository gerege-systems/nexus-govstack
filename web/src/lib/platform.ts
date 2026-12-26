import { useEffect } from 'react';
import { useQuery } from '@tanstack/react-query';
import { request } from './api';

/** Which ways in this deployment offers, and what it is: /auth/sso/config. */
export type Methods = {
  enabled?: boolean;
  provider_name?: string;
  start_url?: string;
  local_login?: boolean;
  eid_login?: boolean;
  username_login?: boolean;
  passkey_login?: boolean;
  dev_login?: boolean;
  /** What this platform is called. */
  name?: string;
  places?: string[];
  /** Where its documents are; empty when it has none. */
  docs_url?: string;
  /** What it wears (lib/theme.ts) until a person chooses. */
  look?: string;
};

export type Place = 'assistant' | 'apps' | 'developer';
const homes: Record<Place, string> = { assistant: '/', apps: '/apps', developer: '/keys' };

export const useMethods = () => useQuery({ queryKey: ['signin-methods'], queryFn: () => request<Methods>('GET', '/auth/sso/config'), staleTime: 60_000 });

/**
 * usePlatform is what this platform is: many are made from the same code, each
 * with a name and only the places it is for (BRAND_NAME, PLATFORM_PLACES).
 */
export function usePlatform() {
  const { data, isPending } = useMethods();
  const listed = Array.isArray(data?.places) ? data.places.filter((p): p is Place => p in homes) : [];
  const places: Place[] = listed.length > 0 ? listed : ['assistant', 'apps'];
  const name = data?.name || 'Nexus';
  useEffect(() => {
    document.title = name;
  }, [name]);
  return {
    name,
    own: name !== 'Nexus',
    isPending,
    docs: data?.docs_url || '',
    look: data?.look,
    has: (place: Place) => places.includes(place),
    home: homes[places[0]!],
  };
}
