// Hand-written API types for the endpoints the app uses today.
//
// These mirror shared/httpapi/openapi.yaml. Once the toolchain is installed, run
// `npm run gen:api` to generate src/api/schema.d.ts from the spec and migrate these to
// the generated types — the spec is the source of truth (and has a drift-guard test).

export type Status = "active" | "cancelled" | "deleted";

export interface ShortURL {
  key: string;
  target: string;
  campaignId: string | null;
  organizationId: string | null;
  customerId: string | null;
  status: Status;
  totalLimit: number;
  dailyLimit: number;
  hourlyLimit: number;
  createdAt: string;
  updatedAt: string;
}

export interface Organization {
  id: string;
  name: string;
  status: Status;
  plan: number;
  createdAt: string;
  updatedAt: string;
}

export interface Entitlements {
  plan: number;
  maxShortURLs: number; // -1 = unlimited
  customKeys: boolean;
}

export interface Stats {
  key: string;
  total: number;
  byDay: Record<string, number>;
  byHour: Record<string, number>;
  byAgent: Record<string, number>;
  byCountry: Record<string, number>;
}

export interface LoginResult {
  accessToken: string;
  idToken?: string;
  sub?: string;
  email?: string;
}
