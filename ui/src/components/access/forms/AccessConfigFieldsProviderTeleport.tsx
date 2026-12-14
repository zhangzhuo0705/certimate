import { getI18n, useTranslation } from "react-i18next";
import { Button, Form, Input } from "antd";
import { createSchemaFieldRule } from "antd-zod";
import { z } from "zod";

import { useFormNestedFieldsContext } from "./_context";

const AccessConfigFieldsProviderTeleport = () => {
  const { i18n, t } = useTranslation();
  const { parentNamePath } = useFormNestedFieldsContext();
  const formRule = createSchemaFieldRule(z.object({ [parentNamePath]: getSchema({ i18n }) }));

  return (
    <>
      <Form.Item name={[parentNamePath, "proxyAddress"]} label={t("teleport.proxy_address")} rules={[formRule]}>
        <Input placeholder="teleport.example.com:443" />
      </Form.Item>
      <Form.Item name={[parentNamePath, "joinToken"]} label={t("teleport.join_token")} tooltip={t("teleport.persistence_hint")} rules={[formRule]}>
        <Input.Password autoComplete="new-password" />
      </Form.Item>
      <Form.Item label={t("teleport.ca_pins")} tooltip={t("teleport.ca_pins_hint")}>
        <Form.List name={[parentNamePath, "caPins"]}>
          {(fields, { add, remove }) => (
            <div className="flex flex-col gap-2">
              {fields.map(({ key, name }) => (
                <div key={key} className="flex gap-2">
                  <Form.Item name={name} rules={[formRule]} noStyle>
                    <Input placeholder="sha256:..." />
                  </Form.Item>
                  <Button onClick={() => remove(name)}>{t("teleport.remove")}</Button>
                </div>
              ))}
              <Button onClick={() => add()}>{t("teleport.add_pin")}</Button>
            </div>
          )}
        </Form.List>
      </Form.Item>
    </>
  );
};

const getInitialValues = (): Nullish<z.infer<ReturnType<typeof getSchema>>> => ({ caPins: [] });

const getSchema = ({ i18n = getI18n() }: { i18n?: ReturnType<typeof getI18n> }) => {
  const { t } = i18n;
  return z.object({
    proxyAddress: z.string().min(1, t("teleport.required")),
    joinToken: z.string().min(1, t("teleport.required")),
    caPins: z.array(z.string().min(1)).optional(),
  });
};

export default Object.assign(AccessConfigFieldsProviderTeleport, { getInitialValues, getSchema });
