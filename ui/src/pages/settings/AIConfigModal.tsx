import { useCallback, useEffect, useState } from "react";
import {
  Alert,
  Button,
  Form,
  Input,
  Modal,
  Select,
  Space,
  Switch,
  message,
} from "antd";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import {
  api,
  type AIConfig,
  type AIDeploymentCandidate,
  type AIConfigTestResult,
  type AIPreset,
  type AIPresetDictionary,
  type AIProxyMode,
} from "../../api";
import { OutboundHostAccess, useOutboundHostAccess } from "../../components/OutboundHostAccess";
import { Button as ActionButton } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";

/**
 * presetLabel words a preset's stable name; a name this console has no label
 * for - a preset a newer server added - is shown as the server spells it.
 */
export const presetLabel = (t: TFunction, preset: string) =>
  preset ? t(`ai.presetName.${preset}`, { defaultValue: preset }) : preset;

/**
 * usePresetDictionary loads the server's preset table while the dialog is
 * open: the addresses, starting models and image switches a preset fills in
 * are the server's, the same table a create fills from.
 */
function usePresetDictionary(open: boolean) {
  const [dictionary, setDictionary] = useState<AIPresetDictionary | null>(null);
  const [error, setError] = useState<string | null>(null);
  const load = useCallback(() => {
    setError(null);
    api
      .aiPresets()
      .then(setDictionary)
      .catch((e) => setError((e as Error).message));
  }, []);
  useEffect(() => {
    if (open && !dictionary) load();
  }, [open, dictionary, load]);
  return { dictionary, error, retry: load };
}

/** IMAGE_RESULTS word each answer of the image check. */
const IMAGE_RESULTS: Record<
  NonNullable<AIConfigTestResult["image"]>,
  { type: "success" | "warning" | "info"; text: string }
> = {
  accepted: { type: "success", text: "ai.imageAccepted" },
  ignored: { type: "warning", text: "ai.imageIgnored" },
  rejected: { type: "warning", text: "ai.imageRejected" },
  unknown: { type: "info", text: "ai.imageUnknown" },
};

/**
 * TEST_RESULTS word each answer the server's connection test distinguishes.
 * The distinctions are the ones an operator acts on differently: a wrong
 * address, a wrong key, a model the endpoint does not serve, a host the
 * platform refuses to call, and a service that does not answer at all.
 */
const TEST_RESULTS: Record<
  AIConfigTestResult["outcome"],
  { type: "success" | "warning" | "error"; text: string }
> = {
  ok: { type: "success", text: "ai.testOk" },
  connection: { type: "error", text: "ai.testConnection" },
  blocked: { type: "error", text: "ai.testBlocked" },
  auth: { type: "error", text: "ai.testAuth" },
  path: { type: "error", text: "ai.testPath" },
  model: { type: "error", text: "ai.testModel" },
  http: { type: "warning", text: "ai.testHttp" },
};

interface FormValues {
  source: "external" | "inference_service";
  deployment_id?: number;
  preset: AIPreset;
  name: string;
  base_url: string;
  model: string;
  api_key?: string;
  is_default: boolean;
  proxy_mode: AIProxyMode;
  proxy_url?: string;
  image_input: boolean;
}

/**
 * AIConfigModal adds an AI service, or edits one in place. An edit is
 * prefilled from the stored service and leaves the key blank, because the API
 * never sends a key back: a blank field keeps the stored one, and typing a new
 * key replaces it. A custom proxy is the same: the stored one is only ever
 * shown masked, so a blank field keeps it.
 */
export default function AIConfigModal({
  open,
  editing,
  onClose,
  onDone,
}: {
  open: boolean;
  editing?: AIConfig;
  onClose: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation("settings");
  const [form] = Form.useForm<FormValues>();
  const baseURL = Form.useWatch("base_url", form) as string | undefined;
  const [source, setSource] = useState<FormValues["source"]>("external");
  const [deploymentID, setDeploymentID] = useState<number | undefined>();
  const proxyMode = Form.useWatch("proxy_mode", form) as AIProxyMode | undefined;
  const external = source === "external";
  const outboundAccess = useOutboundHostAccess(external ? [baseURL ?? ""] : [], open && external);
  const { dictionary, error: dictionaryError, retry } = usePresetDictionary(open && external);
  const [deployments, setDeployments] = useState<AIDeploymentCandidate[] | null>(null);
  const [deploymentsError, setDeploymentsError] = useState<string | null>(null);
  const [deploymentAttempt, setDeploymentAttempt] = useState(0);
  const [loadedModels, setLoadedModels] = useState<string[]>([]);
  const [modelLoadMessage, setModelLoadMessage] = useState<string | null>(null);
  const [loadingModels, setLoadingModels] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [testing, setTesting] = useState<"text" | "image" | null>(null);
  const [testResult, setTestResult] = useState<AIConfigTestResult | null>(null);

  // A result belongs to the address it was measured against; a new dialog
  // starts without one.
  useEffect(() => {
    if (!open) setTestResult(null);
  }, [open]);
  useEffect(() => {
    if (!open) return;
    setSource(editing?.source || "external");
    setDeploymentID(editing?.deployment_id);
  }, [open, editing]);
  useEffect(() => {
    setDeployments(null);
    setDeploymentsError(null);
    if (!open || source !== "inference_service") return;
    const controller = new AbortController();
    api.aiDeployments(controller.signal).then((list) => {
      if (!controller.signal.aborted) setDeployments(list.items);
    }).catch((e) => {
      if (!controller.signal.aborted) setDeploymentsError((e as Error).message);
    });
    return () => controller.abort();
  }, [open, source, editing?.id, deploymentAttempt]);

  const presets = dictionary?.presets ?? [];
  // The stored custom proxy, kept while the field is left blank.
  const storedProxy = editing?.proxy_mode === "custom" ? editing.proxy_url : undefined;

  const onPreset = (value: AIPreset) => {
    const p = presets.find((x) => x.name === value);
    if (p) {
      form.setFieldsValue({ base_url: p.base_url, model: p.model, image_input: p.image_input });
      return;
    }
    // Custom endpoints have no declared modality contract.  Reset to the
    // safe default instead of carrying the previous preset's image capability
    // into a different service.
    form.setFieldValue("image_input", false);
  };

  const first = presets[0];
  const initialValues: FormValues = editing
    ? {
        source: editing.source || "external",
        deployment_id: editing.deployment_id,
        preset: editing.preset,
        name: editing.name,
        base_url: editing.base_url,
        model: editing.model,
        api_key: "",
        is_default: editing.is_default,
        proxy_mode: editing.proxy_mode || "management",
        proxy_url: "",
        image_input: editing.image_input,
      }
    : {
        source: "external",
        preset: first?.name ?? "",
        name: "",
        base_url: first?.base_url ?? "",
        model: first?.model ?? "",
        api_key: "",
        is_default: true,
        proxy_mode: "management",
        proxy_url: "",
        image_input: first?.image_input ?? false,
      };

  // proxyFields is the proxy choice as a request carries it: the URL only for
  // custom and only when typed, so a blank field keeps the stored proxy.
  const proxyFields = (values: FormValues) => ({
    proxy_mode: values.proxy_mode,
    ...(values.proxy_mode === "custom" && values.proxy_url ? { proxy_url: values.proxy_url } : {}),
  });

  const loadModels = async () => {
    const fields: (keyof FormValues)[] = ["base_url"];
    if (form.getFieldValue("proxy_mode") === "custom") fields.push("proxy_url");
    const valid = await form.validateFields(fields).catch(() => null);
    if (!valid) return;
    const values = form.getFieldsValue();
    setLoadingModels(true);
    setModelLoadMessage(null);
    try {
      await outboundAccess.authorize();
      const result = await api.aiConfigModels({
        id: editing?.id,
        base_url: values.base_url,
        api_key: values.api_key || undefined,
        ...proxyFields(values),
      });
      if (result.outcome === "ok" && result.models?.length) {
        setLoadedModels(result.models);
        setModelLoadMessage(t("ai.modelLoaded", { count: result.models.length }));
      } else {
        setLoadedModels([]);
        const key = result.outcome === "connection" ? "ai.modelLoadConnection"
          : result.outcome === "blocked" ? "ai.modelLoadBlocked"
            : result.outcome === "auth" ? "ai.modelLoadAuth"
              : result.models?.length === 0 ? "ai.modelLoadEmpty" : "ai.modelLoadHttp";
        setModelLoadMessage(t(key));
      }
    } catch (e) {
      setLoadedModels([]);
      setModelLoadMessage(t("ai.modelLoadConnection"));
    } finally {
      setLoadingModels(false);
    }
  };

  // test asks the endpoint about the values in the form, before they are
  // saved: only the address and the model are required, so an operator can try
  // an address without having filled in a name yet. The other values are read
  // unvalidated - a key typed here is what the test must use. checkImage also
  // sends a small image and sets the image switch from the answer.
  const test = async (checkImage: boolean) => {
    const fields: (keyof FormValues)[] = ["base_url", "model"];
    if (form.getFieldValue("proxy_mode") === "custom") fields.push("proxy_url");
    const valid = await form.validateFields(fields).catch(() => null);
    if (!valid) return;
    const values = form.getFieldsValue();
    setTesting(checkImage ? "image" : "text");
    setTestResult(null);
    try {
      await outboundAccess.authorize();
      const result = await api.testAIConfig({
        id: editing?.id,
        base_url: values.base_url,
        // An empty key on an edit means "keep the stored one"; the server
        // uses it only for the service's own address.
        api_key: values.api_key || undefined,
        model: values.model,
        ...proxyFields(values),
        ...(checkImage ? { check_image: true } : {}),
      });
      setTestResult(result);
      // Only a definite answer moves the switch; an unknown one leaves the
      // operator's choice alone.
      if (result.image === "accepted") form.setFieldsValue({ image_input: true });
      // An endpoint that answered without seeing the image is as good as
      // one that refused it: a pasted screenshot would be dropped silently.
      if (result.image === "rejected" || result.image === "ignored") form.setFieldsValue({ image_input: false });
    } catch (e) {
      // The test request itself failed (an invalid address, an expired
      // session) rather than the endpoint answering badly.
      message.error(t("error.save", { detail: (e as Error).message }));
    } finally {
      setTesting(null);
    }
  };

  const submit = async () => {
    if (external ? !dictionary : !deployments?.some(choice => choice.deployment_id === deploymentID)) return;
    // A rejected validation leaves the dialog open on the fields it marked;
    // it is not a failed save, so it shows no message.
    const v = await form.validateFields().catch(() => null);
    if (!v) return;
    setSubmitting(true);
    try {
      if (external) await outboundAccess.authorize();
      if (editing) {
        await api.updateAIConfig(editing.id, {
          name: v.name,
          source,
          ...(source === "inference_service" ? { deployment_id: deploymentID } : {
            preset: v.preset,
            base_url: v.base_url,
            model: v.model,
          }),
          is_default: !!v.is_default,
          ...(source === "external" ? { image_input: !!v.image_input, ...proxyFields(v) } : {}),
          // Left out unless typed, so the stored key survives the edit.
          ...(external && v.api_key ? { api_key: v.api_key } : {}),
        });
        message.success(t("ai.updated"));
      } else {
        await api.createAIConfig({
          name: v.name,
          source,
          ...(source === "inference_service" ? { deployment_id: deploymentID } : {
            preset: v.preset,
            base_url: v.base_url,
            api_key: v.api_key ?? "",
            model: v.model,
          }),
          is_default: !!v.is_default,
          ...(source === "external" ? { image_input: !!v.image_input, ...proxyFields(v) } : {}),
        });
        message.success(t("ai.added"));
      }
      form.resetFields();
      setTestResult(null);
      onDone();
    } catch (e) {
      message.error(t(editing ? "error.update" : "error.add", { detail: (e as Error).message }));
    } finally {
      setSubmitting(false);
    }
  };

  const result = testResult ? TEST_RESULTS[testResult.outcome] ?? TEST_RESULTS.http : null;
  const imageResult = testResult?.image ? IMAGE_RESULTS[testResult.image] : null;

  return (
    <Modal
      title={editing ? t("ai.editService") : t("ai.addService")}
      open={open}
      onCancel={onClose}
      onOk={submit}
      confirmLoading={submitting}
      okButtonProps={{ disabled: external ? !dictionary : !deployments?.some(choice => choice.deployment_id === deploymentID) }}
      okText={editing ? t("common.save") : t("common.add")}
      cancelText={t("common.cancel")}
      destroyOnHidden
    >
      <label style={{ display: "block", marginBottom: 16 }}>
        <span style={{ display: "block", marginBottom: 8 }}>{t("ai.source")}</span>
        <select aria-label={t("ai.source")} value={source} onChange={(event) => setSource(event.target.value as FormValues["source"])}>
          <option value="external">{t("ai.sourceExternal")}</option>
          <option value="inference_service">{t("ai.sourceInferenceService")}</option>
        </select>
      </label>
      {external && !dictionary && dictionaryError && (
        <Alert
          type="error"
          showIcon
          message={t("ai.presetsFailed", { detail: dictionaryError })}
          action={
            <Button size="small" onClick={retry}>
              {t("ai.retry")}
            </Button>
          }
        />
      )}
      {external && !dictionary && !dictionaryError && <Spinner label={t("ai.presetsLoading")} />}
      {(!external || dictionary) && (
        <>
          <Form
            key={editing ? `edit-${editing.id}` : "add"}
            form={form}
            layout="vertical"
            initialValues={initialValues}
          >
            <Form.Item label={t("ai.name")} name="name" rules={[{ required: true, whitespace: true, message: t("ai.nameRequired") }]}>
              <Input placeholder={t("ai.namePlaceholder")} />
            </Form.Item>
            {source === "inference_service" ? (
              <div style={{ marginBottom: 16 }}>
                <label style={{ display: "block" }}>
                  <span style={{ display: "block", marginBottom: 8 }}>{t("ai.deployment")}</span>
                  <select
                    value={deploymentID ?? ""}
                    onChange={(event) => { const next = event.target.value ? Number(event.target.value) : undefined; setDeploymentID(next); form.setFieldValue("deployment_id", next); }}
                    disabled={!deployments}
                  >
                    <option value="">{deploymentsError ? t("ai.deploymentsFailed", { detail: deploymentsError })
                      : !deployments ? t("ai.deploymentsLoading")
                      : deployments.length ? t("ai.deploymentRequired") : t("ai.deploymentsEmpty")}</option>
                    {(deployments ?? []).map((deployment) => <option key={deployment.deployment_id} value={deployment.deployment_id}>{deployment.name || deployment.served_name} · {deployment.served_name}</option>)}
                  </select>
                </label>
                {deploymentsError && <ActionButton type="button" size="sm" variant="link" onClick={() => setDeploymentAttempt(value => value + 1)}>{t("ai.retry")}</ActionButton>}
              </div>
            ) : (
              <>
            <Form.Item label={t("ai.preset")} name="preset" rules={[{ required: true }]}>
              <Select
                options={presets.map((preset) => ({ value: preset.name, label: presetLabel(t, preset.name) }))}
                onChange={onPreset}
              />
            </Form.Item>
            <Form.Item
              label={t("ai.baseUrl")}
              name="base_url"
              extra={t("ai.baseUrlHint")}
              rules={[{ required: true, whitespace: true, message: t("ai.baseUrlRequired") }]}
            >
              <Input placeholder="https://api.deepseek.com" />
            </Form.Item>
            <OutboundHostAccess access={outboundAccess} />
            <Form.Item label={t("ai.model")} name="model" rules={[{ required: true, whitespace: true, message: t("ai.modelRequired") }]}>
              <Input placeholder={first?.model || undefined} />
            </Form.Item>
            <ActionButton type="button" size="sm" variant="link" onClick={() => void loadModels()} loading={loadingModels}>{t("ai.modelLoad")}</ActionButton>
            {modelLoadMessage && <Notice tone={loadedModels.length ? "info" : "warning"} role="status" title={modelLoadMessage} />}
            {loadedModels.length > 0 && (
              <label style={{ display: "block", marginBottom: 16 }}>
                <span style={{ display: "block", marginBottom: 8 }}>{t("ai.modelPick")}</span>
                <select
                  aria-label={t("ai.modelPick")}
                  value=""
                  onChange={(event) => form.setFieldValue("model", event.target.value)}
                >
                  <option value="" disabled>{t("ai.modelPick")}</option>
                  {loadedModels.map((model) => <option key={model} value={model}>{model}</option>)}
                </select>
              </label>
            )}
            <Form.Item
              label={t("ai.upstreamKey")}
              name="api_key"
              rules={editing ? [] : [{ required: true, whitespace: true, message: t("ai.keyRequired") }]}
            >
              <Input.Password placeholder={editing ? t("ai.keyKeep") : "sk-…"} autoComplete="new-password" />
            </Form.Item>
            <Form.Item label={t("ai.proxy")} name="proxy_mode" extra={proxyMode ? t(`ai.proxyModeHint.${proxyMode}`) : undefined}>
              <Select options={dictionary?.proxy_modes.map((mode) => ({ value: mode, label: t(`ai.proxyMode.${mode}`) }))} />
            </Form.Item>
            {proxyMode === "custom" && (
              <Form.Item
                label={t("ai.proxyUrl")}
                name="proxy_url"
                extra={storedProxy ? t("ai.proxyUrlStored", { url: storedProxy }) : t("ai.proxyUrlHint")}
                rules={storedProxy ? [] : [{ required: true, whitespace: true, message: t("ai.proxyUrlRequired") }]}
              >
                <Input
                  placeholder={storedProxy ? t("ai.keyKeep") : "http://user:password@proxy.example.com:3128"}
                  autoComplete="off"
                />
              </Form.Item>
            )}
            <Form.Item label={t("ai.imageInput")} extra={t("ai.imageInputHint")}>
              <Space>
                <Form.Item name="image_input" valuePropName="checked" noStyle>
                  <Switch aria-label={t("ai.imageInput")} />
                </Form.Item>
                <Button size="small" onClick={() => test(true)} loading={testing === "image"} disabled={testing === "text"}>
                  {t("ai.imageCheck")}
                </Button>
              </Space>
            </Form.Item>
              </>
            )}
            <Form.Item
              label={t("ai.setDefault")}
              name="is_default"
              valuePropName="checked"
              // While any service is stored exactly one of them is the one the
              // assistant uses, and the server refuses to clear the mark on that one
              // rather than leaving every stored service unused. The switch cannot
              // therefore offer to clear it: turning it off here would only produce a
              // rejection the operator cannot act on from this dialog.
              extra={editing?.is_default ? t("ai.defaultLocked") : undefined}
            >
              <Switch disabled={editing?.is_default} />
            </Form.Item>
          </Form>
          {source !== "inference_service" && <Space direction="vertical" size={8} style={{ width: "100%" }}>
            <Button onClick={() => test(false)} loading={testing === "text"} disabled={testing === "image"}>
              {t("ai.test")}
            </Button>
            {testResult && result && (
              <Alert
                type={result.type}
                showIcon
                message={t(result.text)}
                description={
                  <span className="text-fg-muted">
                    {[
                      testResult.detail,
                      t("ai.testAddress", { url: testResult.base_url }),
                      t("ai.testLatency", { ms: testResult.latency_ms }),
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </span>
                }
              />
            )}
            {imageResult && (
              <Alert
                type={imageResult.type}
                showIcon
                message={t(imageResult.text)}
                description={testResult?.image_detail ? <span className="text-fg-muted">{testResult.image_detail}</span> : undefined}
              />
            )}
          </Space>}
        </>
      )}
    </Modal>
  );
}
