// TypeScript types for the billing API (api/encode.go).

export const NEVER = "0001-01-01T00:00:00Z";

export interface Invoice {
  id: string;
  amount_cents: number;
  paid_at: string;
}

export function isPaid(invoice: Invoice): boolean {
  return invoice.paid_at !== NEVER;
}
