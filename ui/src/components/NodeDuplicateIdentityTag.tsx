import { useTranslation } from "react-i18next";

import type { Node } from "../api";
import { Badge } from "./ui/badge";
import { Tooltip } from "./ui/tooltip";

type DuplicateNode = Pick<Node, "duplicate_host" | "duplicate_seen_at">;

/**
 * Two hosts presenting one node's identity: each agent's registration replaces
 * the other's session, so the node's name and hostname keep changing and every
 * stream through it is cut. The server names the host that took the node last,
 * while that trade is recent, so an operator can act on it instead of watching
 * a node rename itself.
 */
export function NodeDuplicateIdentityTag({ node }: { node: DuplicateNode }) {
  const { t } = useTranslation("nodes");
  if (!node.duplicate_host) return null;
  const detail = t("duplicateIdentity.detail", { host: node.duplicate_host });
  return (
    <Tooltip content={detail}>
      <span tabIndex={0} className="inline-flex cursor-help items-center" aria-label={t("duplicateIdentity.label") + " · " + detail}>
        <Badge variant="dot" size="sm" status="warning">{t("duplicateIdentity.label")}</Badge>
      </span>
    </Tooltip>
  );
}
