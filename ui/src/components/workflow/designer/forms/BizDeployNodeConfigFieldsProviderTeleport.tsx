import { useEffect, useRef, useState } from "react";
import { getI18n, useTranslation } from "react-i18next";
import { Alert, Form, Input, Select } from "antd";
import { createSchemaFieldRule } from "antd-zod";
import { z } from "zod";

import { get } from "@/api/_api";

import { useFormNestedFieldsContext } from "./_context";
import BizDeployNodeConfigFieldsProviderSSH from "./BizDeployNodeConfigFieldsProviderSSH";

type Cluster = { name: string };
type Node = { id: string; hostname: string; address: string; labels?: Record<string, string> };

const BizDeployNodeConfigFieldsProviderTeleport = () => {
  const { i18n, t } = useTranslation();
  const { parentNamePath } = useFormNestedFieldsContext();
  const form = Form.useFormInstance();
  const accessId = Form.useWatch<string>("providerAccessId", { form, preserve: true });
  const cluster = Form.useWatch<string>([parentNamePath, "cluster"], { form, preserve: true });
  const previousAccessId = useRef(accessId);
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [nodes, setNodes] = useState<Node[]>([]);
  const [loadingClusters, setLoadingClusters] = useState(false);
  const [loadingNodes, setLoadingNodes] = useState(false);
  const [error, setError] = useState("");
  const formRule = createSchemaFieldRule(z.object({ [parentNamePath]: getSchema({ i18n }) }));

  useEffect(() => {
    if (previousAccessId.current && previousAccessId.current !== accessId) {
      form.setFieldValue([parentNamePath, "cluster"], undefined);
      form.setFieldValue([parentNamePath, "nodeId"], undefined);
    }
    previousAccessId.current = accessId;
    setClusters([]);
    setNodes([]);
    setError("");
    if (!accessId) return;
    let canceled = false;
    setLoadingClusters(true);
    get<Cluster[]>({ url: `/api/teleport/${encodeURIComponent(accessId)}/clusters` })
      .then((response) => { if (!canceled) setClusters(response.data); })
      .catch((err) => { if (!canceled) setError(String(err)); })
      .finally(() => { if (!canceled) setLoadingClusters(false); });
    return () => { canceled = true; };
  }, [accessId, form, parentNamePath]);

  useEffect(() => {
    setNodes([]);
    if (!accessId || !cluster) return;
    setError("");
    let canceled = false;
    setLoadingNodes(true);
    get<Node[]>({ url: `/api/teleport/${encodeURIComponent(accessId)}/nodes?cluster=${encodeURIComponent(cluster)}` })
      .then((response) => { if (!canceled) setNodes(response.data); })
      .catch((err) => { if (!canceled) setError(String(err)); })
      .finally(() => { if (!canceled) setLoadingNodes(false); });
    return () => { canceled = true; };
  }, [accessId, cluster]);

  return (
    <>
      {error && <Alert type="error" showIcon message={error} className="mb-4" />}
      <Form.Item name={[parentNamePath, "cluster"]} label={t("teleport.cluster")} rules={[formRule]}>
        <Select
          loading={loadingClusters}
          options={clusters.map((item) => ({ value: item.name, label: item.name }))}
          onChange={() => form.setFieldValue([parentNamePath, "nodeId"], undefined)}
          placeholder={t("teleport.select_cluster")}
          showSearch
        />
      </Form.Item>
      <Form.Item name={[parentNamePath, "nodeId"]} label={t("teleport.node")} rules={[formRule]}>
        <Select
          loading={loadingNodes}
          disabled={!cluster}
          options={nodes.map((item) => ({ value: item.id, label: `${item.hostname} (${item.id})` }))}
          placeholder={t("teleport.select_node")}
          showSearch
          optionFilterProp="label"
        />
      </Form.Item>
      <Form.Item name={[parentNamePath, "login"]} label={t("teleport.login")} rules={[formRule]}>
        <Input autoComplete="off" placeholder="root" />
      </Form.Item>
      <BizDeployNodeConfigFieldsProviderSSH />
    </>
  );
};

const getInitialValues = () => BizDeployNodeConfigFieldsProviderSSH.getInitialValues();

const getSchema = ({ i18n = getI18n() }: { i18n?: ReturnType<typeof getI18n> }) => {
  const { t } = i18n;
  return z.object({
    cluster: z.string().min(1, t("teleport.required")),
    nodeId: z.string().min(1, t("teleport.required")),
    login: z.string().min(1, t("teleport.required")),
  });
};

export default Object.assign(BizDeployNodeConfigFieldsProviderTeleport, { getInitialValues, getSchema });
