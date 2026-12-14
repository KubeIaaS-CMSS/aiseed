import { useTranslation } from "react-i18next";
import type { DeclaredRoute } from "../inferenceApi";
import CopyButton from "./CopyButton";

export default function DeclaredRoutes({ routes }: { routes?: DeclaredRoute[] }) {
  const { t } = useTranslation("inferenceTemplates");
  if (!routes?.length) return null;
  return <section aria-label={t("declaredRoutes.title")}>
    <h4>{t("declaredRoutes.title")}</h4>
    {routes.map((route) => <details key={route.name}>
      <summary>{route.methods.join(", ")} {route.path}</summary>
      {route.example && <>
        <pre>{route.example.curl}</pre><CopyButton text={route.example.curl} label={t("declaredRoutes.copyCurl")} />
        <pre>{route.example.python}</pre><CopyButton text={route.example.python} label={t("declaredRoutes.copyPython")} />
      </>}
    </details>)}
  </section>;
}
