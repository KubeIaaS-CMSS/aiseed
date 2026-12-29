import type { ReactNode } from "react";
import { Badge, type BadgeStatus } from "../components/ui/badge";

/**
 * Shared presentation pieces for the tenant management screens.
 *
 * Native <select>/<input> elements are kept on purpose: the forms submit via
 * FormData and the controls expose their option/role semantics to assistive
 * technology and tests. Only their appearance is aligned with Zeron Design.
 */
export const selectClass =
  "h-9 w-full min-w-0 rounded-lg border border-input bg-transparent px-2.5 text-body text-fg-default outline-none transition-colors hover:border-input-hover focus-visible:ring-1 focus-visible:ring-focus-ring disabled:cursor-not-allowed disabled:opacity-50";

export const tableClass = "w-full border-collapse text-left text-body";
export const thClass = "border-b border-border py-2.5 pr-4 text-label font-medium text-fg-subtle last:pr-0";
export const tdClass = "border-b border-border-subtle py-2.5 pr-4 align-middle last:border-0 last:pr-0";
export const rowClass = "transition-colors hover:bg-hover/60";

/** A full-width content panel with a consistent header, description and action slot. */
export function Panel({ id, title, description, count, action, children }: {
  id?: string;
  title: string;
  description?: string;
  count?: number;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section id={id} aria-label={title} className="scroll-mt-6 overflow-hidden rounded-xl border border-border bg-surface-floating">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border-subtle px-5 py-3.5">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <h2 className="text-heading-sm font-semibold text-fg-default">{title}</h2>
            {count !== undefined && <Badge size="sm" variant="dot" status="neutral" className="tabular-nums">{count}</Badge>}
          </div>
          {description && <p className="mt-0.5 text-label text-fg-subtle">{description}</p>}
        </div>
        {action && <div className="flex shrink-0 items-center gap-2">{action}</div>}
      </div>
      <div className="space-y-4 px-5 py-4">{children}</div>
    </section>
  );
}

/** A nested, tinted work area that separates an editable form from a data table. */
export function FormBar({ title, description, children }: {
  title: string;
  description?: string;
  children: ReactNode;
}) {
  return (
    <div className="rounded-lg border border-border-subtle bg-surface-raised/60 p-4">
      <div className="mb-3">
        <div className="text-body font-medium text-fg-default">{title}</div>
        {description && <p className="mt-0.5 text-label text-fg-subtle">{description}</p>}
      </div>
      {children}
    </div>
  );
}

/** Label + optional hint wrapping a native form control.
 * With htmlFor the label points at an explicit control id; without it the
 * label wraps the control so its accessible name is still derived correctly. */
export function Field({ label, htmlFor, hint, className, children }: {
  label: string;
  htmlFor?: string;
  hint?: ReactNode;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div className={`min-w-0 ${className ?? ""}`}>
      {htmlFor ? <>
        <label htmlFor={htmlFor} className="block text-label font-medium text-fg-muted">{label}</label>
        <div className="mt-1.5">{children}</div>
      </> : <label className="block text-label font-medium text-fg-muted">
        {label}
        <div className="mt-1.5 font-normal">{children}</div>
      </label>}
      {hint && <div className="mt-1.5 text-label text-fg-subtle">{hint}</div>}
    </div>
  );
}

const statusTone: Record<string, BadgeStatus> = {
  active: "success",
  ok: "success",
  suspended: "warning",
  locked: "danger",
  revoked: "neutral",
  deleting: "info",
};

const statusDot: Record<string, string> = {
  active: "bg-success-strong",
  ok: "bg-success-strong",
  suspended: "bg-warning-strong",
  locked: "bg-danger-strong",
  revoked: "bg-fg-subtle",
  deleting: "bg-info-strong",
};

/** Status pill with a semantic colour; falls back to neutral for unknown values. */
export function StatusBadge({ status, label, className }: {
  status: string;
  label: string;
  className?: string;
}) {
  return <Badge variant="dot" status={statusTone[status] ?? "neutral"} size="sm" className={className}>{label}</Badge>;
}

/** Coloured dot for an editable status <select>, so the colour and the control stay one unit. */
export function statusDotClass(status: string): string {
  return statusDot[status] ?? "bg-fg-subtle";
}

/** A quiet empty-state line used inside panels. */
export function EmptyLine({ children }: { children: ReactNode }) {
  return <div className="rounded-lg border border-dashed border-border px-4 py-6 text-center text-body text-fg-subtle">{children}</div>;
}
