import validator from '@rjsf/validator-ajv8';
import type { RJSFSchema, UiSchema } from '@rjsf/utils';

export type StringMap = Record<string, string>;

type ExecutorPlugin = {
    id: string;
    name: string;
    schema?: RJSFSchema;
};

type SetValue = (
    name: string,
    value: unknown,
    options?: { shouldDirty?: boolean; shouldTouch?: boolean; shouldValidate?: boolean },
) => void;

const EDITOR_ERRORS_FIELD = '__editor_errors';
const isSecretKey = (key: string) => /(password|secret|token|private.?key|credential)/i.test(key);

export const schemaEditorMode = (executor: string | undefined, plugins: ExecutorPlugin[]) => {
    if (!executor) return 'json';
    const plugin = plugins.find(candidate => candidate.name === executor || candidate.id === executor);
    return plugin?.schema ? 'schema' : 'json';
};

export const clearExecutorConfigEditorError = (setValue: SetValue) => {
    setValue(`${EDITOR_ERRORS_FIELD}.executor_config`, undefined, {
        shouldDirty: false,
        shouldTouch: false,
        shouldValidate: false,
    });
};

const parseSchemaValue = (value: unknown, propertySchema: RJSFSchema): unknown => {
    if (typeof value !== 'string') return value;

    const type = Array.isArray(propertySchema.type) ? propertySchema.type[0] : propertySchema.type;
    if (type === 'boolean') {
        if (value === 'true') return true;
        if (value === 'false') return false;
    }
    if (type === 'number' || type === 'integer') {
        const parsed = Number(value);
        return Number.isNaN(parsed) ? value : parsed;
    }
    if (type === 'array' || type === 'object') {
        try {
            return JSON.parse(value);
        } catch {
            return value;
        }
    }
    return value;
};

export const toSchemaFormData = (value: StringMap | undefined, schema: RJSFSchema) => {
    const properties = (schema.properties || {}) as Record<string, RJSFSchema>;
    return Object.entries(value || {}).reduce<Record<string, unknown>>((acc, [key, currentValue]) => {
        acc[key] = parseSchemaValue(currentValue, properties[key] || {});
        return acc;
    }, {});
};

export const toExecutorConfig = (formData: Record<string, unknown> | undefined) =>
    Object.entries(formData || {}).reduce<StringMap>((acc, [key, value]) => {
        if (value === undefined || value === null) return acc;
        if (typeof value === 'string') {
            acc[key] = value;
            return acc;
        }
        if (typeof value === 'boolean' || typeof value === 'number') {
            acc[key] = String(value);
            return acc;
        }
        acc[key] = JSON.stringify(value);
        return acc;
    }, {});

export const validateExecutorConfigWithSchema = (value: StringMap | undefined, schema: RJSFSchema) => {
    const result = validator.validateFormData(toSchemaFormData(value, schema), schema);
    if (!result.errors.length) return undefined;
    return result.errors
        .map(error => error.stack || [error.property, error.message].filter(Boolean).join(' '))
        .join('; ');
};

export const buildExecutorConfigUiSchema = (schema: RJSFSchema): UiSchema => {
    const properties = (schema.properties || {}) as Record<string, RJSFSchema>;
    return Object.keys(properties).reduce<UiSchema>((uiSchema, key) => {
        if (isSecretKey(key)) uiSchema[key] = { 'ui:widget': 'password' };
        return uiSchema;
    }, {
        'ui:submitButtonOptions': { norender: true },
        'ui:globalOptions': { label: true },
    });
};
