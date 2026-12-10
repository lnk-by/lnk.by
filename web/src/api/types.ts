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

// ---- pages ----

export type PageConfig = Record<string, unknown>;

export interface LandingPage {
  id: string;
  name: string;
  template: string;
  style: string;
  configuration: PageConfig;
  organizationId: string | null;
  customerId: string | null;
  status: Status;
  url?: string; // public path to the baked static HTML
  createdAt: string;
  updatedAt: string;
}

export interface PageInput {
  name: string;
  template: string;
  configuration: PageConfig;
}

export type FieldType = "text" | "textarea" | "color" | "url" | "tel" | "email" | "image";

export interface TemplateField {
  key: string;
  label: string;
  type: FieldType;
}

export interface PageTemplate {
  name: string;
  label: string;
  fields: TemplateField[];
}
