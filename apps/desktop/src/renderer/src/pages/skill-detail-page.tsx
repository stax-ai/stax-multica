import { useParams } from "react-router";
import { SkillDetailPage as SharedSkillDetailPage } from "@multica/views/skills";

export function SkillDetailPage() {
  const { id } = useParams<{ id: string }>();

  if (!id) return null;
  return <SharedSkillDetailPage skillId={id} />;
}
