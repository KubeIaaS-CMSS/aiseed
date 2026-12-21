export interface RelatedDeletionPreview {
  related_deployments: { id: number; name: string; state: string; instance_count: number; can_delete: boolean; reason_code?: string }[];
  eligible_ids: number[];
  limit: number;
  can_delete: boolean;
  can_delete_with_related: boolean;
}
export function relatedDeletionQuery(ids: number[] = []): string {
  return ids.length ? `cascade_deployment_ids=${ids.join(",")}` : "";
}
