import { build } from 'esbuild';
import crypto from 'node:crypto';
import fs from 'node:fs/promises';
import path from 'node:path';
import { pathToFileURL, fileURLToPath } from 'node:url';

const externalDependencies = [
  'three',
  '@senspace/plugin-core',
  '@senspace/plugin-framework',
  '@senspace/plugin-workbench',
];

const resourceWorkerExternalModules = [
  'three',
  'three-mesh-bvh',
  '@senspace/plugin-framework/resources',
  '@senspace/plugin-framework/spaceAnchor',
  '@senspace/plugin-framework/spatialProfile',
  '@senspace/plugin-framework/spatialProfileSnapshot',
  '@senspace/plugin-framework/utils/math/motionMath',
  '@senspace/plugin-framework/utils/objectTree/findDescendantByName',
];

const validResourcePermissions = new Set([
  'input',
  'state',
  'world',
  'camera',
  'placement',
  'audio',
  'ui',
  'assets',
  'media',
]);

const externalModuleMap = {
  three: '/plugin-host/three.module.js',
  '@senspace/plugin-core': '/plugin-host/plugin-core.js',
  '@senspace/plugin-framework': '/plugin-host/plugin-framework.js',
  '@senspace/plugin-workbench': '/plugin-host/plugin-workbench.js',
};

const sandboxEntry = 'runtime/sandbox-entry.js';

function filterValidResourcePermissions(raw) {
  if (!Array.isArray(raw)) {
    return [];
  }
  const seen = new Set();
  const permissions = [];
  for (const item of raw) {
    if (typeof item !== 'string') {
      continue;
    }
    const trimmed = item.trim();
    if (!validResourcePermissions.has(trimmed) || seen.has(trimmed)) {
      continue;
    }
    seen.add(trimmed);
    permissions.push(trimmed);
  }
  return permissions;
}

// 从插件清单识别 resources-v1 运行时与程序入口，兼容 resourceProgram 与 runtime 两种写法。
function resolveResourceManifest(manifest, defaultEntry) {
  if (!manifest || typeof manifest !== 'object' || Array.isArray(manifest)) {
    return null;
  }
  const program = manifest.resourceProgram;
  if (program && typeof program === 'object' && !Array.isArray(program)) {
    const rawEntry = typeof program.entry === 'string' ? program.entry.trim() : '';
    return {
      runtime: 'resources-v1',
      sourceEntry: rawEntry || defaultEntry,
      permissions: filterValidResourcePermissions(program.permissions ?? manifest.permissions),
    };
  }
  if (manifest.runtime === 'resources-v1') {
    return {
      runtime: 'resources-v1',
      sourceEntry: defaultEntry,
      permissions: filterValidResourcePermissions(manifest.permissions),
    };
  }
  return null;
}

// 限制相对路径只能落在插件源码根目录内，阻止路径逃逸。
function resolveContainedSourceFile(srcDir, relativePath, label) {
  const normalized = toPosixPath(String(relativePath || '').trim()).replace(/^\.?\/*/, '');
  if (!normalized || normalized.includes('..')) {
    throw new Error(`${label} invalid: ${relativePath}`);
  }
  const resolvedRoot = path.resolve(srcDir);
  const resolvedFile = path.resolve(resolvedRoot, normalized);
  if (resolvedFile !== resolvedRoot && !resolvedFile.startsWith(resolvedRoot + path.sep)) {
    throw new Error(`${label} escapes source root: ${relativePath}`);
  }
  return resolvedFile;
}

// 校验并深拷贝纯 JSON 参数面板定义，杜绝函数或非 JSON 值写入发布清单。
function sanitizeOptionsDefinition(value, label) {
  if (value === undefined || value === null) {
    return undefined;
  }
  if (typeof value !== 'object' || Array.isArray(value)) {
    throw new Error(`${label} must be a plain JSON object`);
  }
  const serialized = JSON.stringify(value);
  if (!serialized) {
    throw new Error(`${label} is not JSON serializable`);
  }
  const cloned = JSON.parse(serialized);
  if (!cloned || typeof cloned !== 'object' || Array.isArray(cloned)) {
    throw new Error(`${label} must serialize to a JSON object`);
  }
  return cloned;
}

function toPosixPath(value) {
  return String(value).split(path.sep).join('/');
}

function normalizeDependencyName(specifier) {
  const normalized = String(specifier || '').trim();
  if (!normalized) {
    return '';
  }
  for (const [dependencyName, externalPath] of Object.entries(externalModuleMap)) {
    if (normalized === externalPath) {
      return dependencyName;
    }
  }
  if (normalized.startsWith('@')) {
    const parts = normalized.split('/');
    return parts.length >= 2 ? `${parts[0]}/${parts[1]}` : normalized;
  }
  return normalized.split('/')[0];
}

function extractNodeModulesDependency(inputPath) {
  const normalized = toPosixPath(inputPath);
  const marker = 'node_modules/';
  const index = normalized.lastIndexOf(marker);
  if (index < 0) {
    return '';
  }
  return normalizeDependencyName(normalized.slice(index + marker.length));
}

function createFactoryWrapper({ entryImportPath, pluginId }) {
  return `
import PluginEntry from ${JSON.stringify(entryImportPath)};

const defaultPluginId = ${JSON.stringify(pluginId)};

function normalizeFactory(entry) {
  const candidate =
    entry && typeof entry === 'object' && 'default' in entry
      ? entry.default
      : entry;

  if (
    candidate &&
    typeof candidate === 'object' &&
    typeof candidate.lazyCreate === 'function'
  ) {
    return {
      pluginId: candidate.pluginId || defaultPluginId,
      lazyCreate(context, options) {
        return candidate.lazyCreate(context, options);
      },
      getPluginOptionsDefinition() {
        if (typeof candidate.getPluginOptionsDefinition !== 'function') {
          return null;
        }
        return candidate.getPluginOptionsDefinition();
      },
    };
  }

  if (typeof candidate === 'function') {
    if (typeof candidate.lazyCreate === 'function') {
      return {
        pluginId: candidate.pluginId || defaultPluginId,
        lazyCreate(context, options) {
          return candidate.lazyCreate(context, options);
        },
        getPluginOptionsDefinition() {
          if (typeof candidate.getPluginOptionsDefinition !== 'function') {
            return null;
          }
          return candidate.getPluginOptionsDefinition();
        },
      };
    }

    return {
      pluginId: defaultPluginId,
      async lazyCreate(context, options) {
        return new candidate(context, options);
      },
      getPluginOptionsDefinition() {
        if (typeof candidate.getPluginOptionsDefinition !== 'function') {
          return null;
        }
        return candidate.getPluginOptionsDefinition();
      },
    };
  }

  throw new Error(
    'plugin entry must export a plugin class or plugin factory as its default export'
  );
}

const pluginFactory = normalizeFactory(PluginEntry);

export const pluginId = pluginFactory.pluginId;
export default pluginFactory;
`;
}

function collectRuntimeDependencies(metafile) {
  const externalSet = new Set();
  const bundledSet = new Set();

  for (const output of Object.values(metafile?.outputs || {})) {
    for (const dependency of output.imports || []) {
      if (!dependency.external) {
        continue;
      }
      const normalizedName = normalizeDependencyName(dependency.path);
      if (normalizedName) {
        externalSet.add(normalizedName);
      }
    }
  }

  for (const inputPath of Object.keys(metafile?.inputs || {})) {
    const dependencyName = extractNodeModulesDependency(inputPath);
    if (dependencyName && !externalSet.has(dependencyName)) {
      bundledSet.add(dependencyName);
    }
  }

  return {
    externalDependencies: Array.from(externalSet)
      .sort()
      .map((name) => ({ name, mode: 'external' })),
    bundledDependencies: Array.from(bundledSet)
      .sort()
      .map((name) => ({ name, mode: 'bundled' })),
  };
}

// 创建浏览器直载产物的 external 映射，保留旧入口过渡兼容。
function createDirectRuntimeExternalPlugin() {
  return {
    name: 'senspace-plugin-direct-externals',
    setup(pluginBuild) {
      for (const [dependencyName, externalPath] of Object.entries(
        externalModuleMap
      )) {
        pluginBuild.onResolve(
          {
            filter: new RegExp(
              `^${dependencyName.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`
            ),
          },
          () => ({
            path: externalPath,
            external: true,
          })
        );
      }
      pluginBuild.onResolve(
        { filter: /^(three-mesh-bvh|@senspace\/plugin-framework\/.+)$/ },
        (args) => ({
          path: args.path,
          external: true,
        })
      );
    },
  };
}

// 创建 resources-v1 独立 SES Worker 产物的 external 映射，仅外部化 Worker 实际注入的模块。
function createResourceProgramExternalPlugin() {
  const exactSet = new Set(resourceWorkerExternalModules);
  return {
    name: 'senspace-plugin-resource-externals',
    setup(pluginBuild) {
      pluginBuild.onResolve({ filter: /^[^./]/ }, (args) => {
        if (
          exactSet.has(args.path) ||
          args.path.startsWith('@senspace/plugin-framework/resources/')
        ) {
          return { path: args.path, external: true };
        }
        return undefined;
      });
    },
  };
}

function createSandboxRuntimeAliasPlugin() {
  return {
    name: 'senspace-plugin-sandbox-alias',
    setup(pluginBuild) {
      for (const [dependencyName, externalPath] of Object.entries(
        externalModuleMap
      )) {
        pluginBuild.onResolve(
          {
            filter: new RegExp(
              `^${dependencyName.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`
            ),
          },
          () => ({
            path: externalPath,
            external: true,
          })
        );
      }
    },
  };
}

// 创建沙箱产物的 external 映射，让 Worker 内的受控 require 接管平台模块。
function createSandboxRuntimeExternalPlugin() {
  return {
    name: 'senspace-plugin-sandbox-externals',
    setup(pluginBuild) {
      for (const dependencyName of externalDependencies) {
        pluginBuild.onResolve(
          {
            filter: new RegExp(
              `^${dependencyName.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`
            ),
          },
          () => ({
            path: dependencyName,
            external: true,
          })
        );
      }
    },
  };
}

function parseArgs(argv) {
  const result = {};
  for (let i = 0; i < argv.length; i += 1) {
    const key = argv[i];
    if (!key.startsWith('--')) {
      continue;
    }
    result[key.slice(2)] = argv[i + 1];
    i += 1;
  }
  return result;
}

async function readJSON(filePath) {
  const content = await fs.readFile(filePath, 'utf8');
  return JSON.parse(content);
}

async function fileExists(filePath) {
  try {
    await fs.access(filePath);
    return true;
  } catch {
    return false;
  }
}

// 统一静态资源相对路径格式，只允许保留 `assets/` 目录内的文件。
function normalizeStaticAssetPath(relativePath) {
  const normalized = toPosixPath(String(relativePath || '').trim())
    .replace(/^\.?\/*/, '');
  if (!normalized || normalized.includes('..')) {
    return '';
  }
  if (!normalized.startsWith('assets/')) {
    return '';
  }
  return normalized;
}

// 收集插件源码目录下需要随运行产物一起发布的静态资源列表。
async function collectPluginStaticAssets(srcDir) {
  const assetsDir = path.join(srcDir, 'assets');
  if (!(await fileExists(assetsDir))) {
    return [];
  }

  const collected = [];
  const walk = async (currentDir) => {
    const entries = await fs.readdir(currentDir, { withFileTypes: true });
    for (const entry of entries) {
      const nextPath = path.join(currentDir, entry.name);
      if (entry.isDirectory()) {
        await walk(nextPath);
        continue;
      }
      const relativePath = normalizeStaticAssetPath(
        path.relative(srcDir, nextPath)
      );
      if (relativePath) {
        collected.push(relativePath);
      }
    }
  };

  await walk(assetsDir);
  return collected.sort();
}

// 将声明过的静态资源复制到最终运行产物目录，保持相对路径不变。
async function copyPluginStaticAssets(srcDir, outDir, assetPaths) {
  for (const assetPath of assetPaths) {
    const sourcePath = path.join(srcDir, assetPath);
    const targetPath = path.join(outDir, assetPath);
    await fs.mkdir(path.dirname(targetPath), { recursive: true });
    await fs.copyFile(sourcePath, targetPath);
  }
}

// 合并源 manifest.json 与服务端锁定的 manifest.snapshot.json，避免快照覆盖掉 runtime/resourceProgram/optionsDefinition。
async function loadManifest(srcDir) {
  const manifestPath = path.join(srcDir, 'manifest.json');
  const snapshotPath = path.join(srcDir, 'manifest.snapshot.json');
  const hasBase = await fileExists(manifestPath);
  const hasSnapshot = await fileExists(snapshotPath);
  if (!hasBase && !hasSnapshot) {
    return readJSON(manifestPath);
  }
  const baseManifest = hasBase ? await readJSON(manifestPath) : {};
  const snapshotManifest = hasSnapshot ? await readJSON(snapshotPath) : {};
  return { ...baseManifest, ...snapshotManifest };
}

// 复用 display-prebuilder 提供的宿主同源 SDK 垫片加载单个静态导出，不实例化插件。
async function loadStaticEntryExport(sdk, helper, entry, exportName, outDir) {
  const sdkNamespaces = {
    three: 'pluginThree',
    '@senspace/plugin-core': 'pluginCore',
    '@senspace/plugin-workbench': 'pluginWorkbench',
    '@senspace/plugin-framework/sandbox': 'pluginSandbox',
  };
  const temporary = await fs.mkdtemp(path.join(outDir, '.display-build-'));
  try {
    const modulePath = path.join(temporary, 'entry.mjs');
    await build({
      stdin: {
        contents: `export { ${exportName} as default } from ${JSON.stringify(entry)};`,
        resolveDir: path.dirname(entry),
        loader: 'ts',
      },
      outfile: modulePath,
      bundle: true,
      platform: 'node',
      format: 'esm',
      target: 'node22',
      plugins: [{
        name: 'display-builder-sdk',
        setup(builder) {
          builder.onResolve({ filter: /^@senspace\/plugin-framework$/ }, () => ({ path: helper, external: true }));
          builder.onResolve({ filter: /^(three|@senspace\/plugin-(core|workbench|framework\/sandbox))$/ }, args => ({
            path: args.path, namespace: 'display-sdk',
          }));
          builder.onResolve({ filter: /.*/, namespace: 'display-sdk' }, args =>
            args.path === helper ? { path: helper, external: true } : undefined);
          // 所有 SDK 和 Three.js 引用同一份宿主模块，保持构造器与缓存格式一致。
          builder.onLoad({ filter: /.*/, namespace: 'display-sdk' }, args => {
            const name = sdkNamespaces[args.path];
            const exports = Object.keys(sdk[name]).filter(key => /^[A-Za-z_$][\w$]*$/.test(key) && key !== 'default');
            return {
              contents: `import { ${name} as sdk } from ${JSON.stringify(helper)};\n` +
                exports.map(key => `export const ${key} = sdk[${JSON.stringify(key)}];`).join('\n'),
              loader: 'js',
            };
          });
        },
      }],
    });
    const { default: exported } = await import(pathToFileURL(modulePath).href);
    return exported;
  } finally {
    await fs.rm(temporary, { recursive: true, force: true });
  }
}

// 构建容器先静态发现接口；没有接口的插件不在 Node 中执行入口。
async function prebuildPluginDisplay(entry, outDir) {
  const helper = fileURLToPath(new URL('./display-prebuilder.mjs', import.meta.url));
  const sdk = await import(pathToFileURL(helper).href);
  const exportName = sdk.findPluginPrebuildExport(entry);
  if (!exportName) return undefined;
  const builder = await loadStaticEntryExport(sdk, helper, entry, exportName, outDir);
  const { artifacts, renderEntries } = await sdk.buildPluginDisplay(builder);
  const catalog = {};
  await fs.mkdir(path.join(outDir, 'display'), { recursive: true });
  for (const { filename, payload, sha256, bytes, keys } of artifacts) {
    const artifactPath = path.join(outDir, 'display', filename);
    await fs.writeFile(artifactPath, payload);
    await sdk.writePluginCompressedArtifacts(artifactPath, payload);
    for (const key of keys) catalog[key] ??= { url: `display/${filename}`, sha256, bytes };
  }
  return { displayArtifacts: catalog, ...(renderEntries.length ? { displayEntries: renderEntries } : {}) };
}

// 优先读取 manifest 纯 JSON optionsDefinition；未声明时仅在 AST 静态发现导出后执行静态读取。
async function extractPluginOptionsDefinition(manifest, entry, outDir) {
  if (manifest && Object.prototype.hasOwnProperty.call(manifest, 'optionsDefinition')) {
    const sanitized = sanitizeOptionsDefinition(manifest.optionsDefinition, 'manifest.optionsDefinition');
    return sanitized ? { optionsDefinition: sanitized } : undefined;
  }
  const helper = fileURLToPath(new URL('./display-prebuilder.mjs', import.meta.url));
  const sdk = await import(pathToFileURL(helper).href);
  const discovered = typeof sdk.findPluginOptionsDefinitionExport === 'function'
    ? sdk.findPluginOptionsDefinitionExport(entry)
    : null;
  if (!discovered) {
    return undefined;
  }
  const exported = await loadStaticEntryExport(sdk, helper, entry, discovered.exportName, outDir);
  let rawDefinition;
  if (discovered.kind === 'member') {
    const getter = exported?.getPluginOptionsDefinition;
    if (typeof getter !== 'function') {
      throw new Error('getPluginOptionsDefinition must be a callable static function');
    }
    rawDefinition = await getter.call(exported);
  } else if (discovered.kind === 'function') {
    if (typeof exported !== 'function') {
      throw new Error('exported getPluginOptionsDefinition must be a function');
    }
    rawDefinition = await exported();
  } else {
    rawDefinition = typeof exported === 'function' ? await exported() : exported;
  }
  const sanitized = sanitizeOptionsDefinition(rawDefinition, 'optionsDefinition');
  return sanitized ? { optionsDefinition: sanitized } : undefined;
}

async function main() {
  const args = parseArgs(process.argv.slice(2));
  const srcDir = args.src;
  const outDir = args.out;
  const pluginId = args['plugin-id'];
  const version = args.version;
  const releaseId = args['release-id'];

  if (!srcDir || !outDir || !pluginId || !version || !releaseId) {
    throw new Error('missing required args: --src --out --plugin-id --version --release-id');
  }

  const manifest = await loadManifest(srcDir);
  const entry = (manifest.entry || manifest.main || 'src/index.ts').trim();
  const entryFile = resolveContainedSourceFile(srcDir, entry, 'entry');
  if (!(await fileExists(entryFile))) {
    throw new Error(`entry file not found: ${entry}`);
  }
  const resourceConfig = resolveResourceManifest(manifest, entry);
  const resourceEntryFile = resourceConfig
    ? resolveContainedSourceFile(srcDir, resourceConfig.sourceEntry, 'resourceProgram.entry')
    : null;
  if (resourceEntryFile && !(await fileExists(resourceEntryFile))) {
    throw new Error(`resourceProgram entry file not found: ${resourceConfig.sourceEntry}`);
  }
  const staticAssets = await collectPluginStaticAssets(srcDir);
  const entryImportPath = (() => {
    const relativePath = toPosixPath(path.relative(srcDir, entryFile));
    return relativePath.startsWith('.') ? relativePath : `./${relativePath}`;
  })();

  await fs.mkdir(path.join(outDir, 'runtime'), { recursive: true });
  await fs.copyFile(
    path.join(srcDir, 'manifest.snapshot.json'),
    path.join(outDir, 'manifest.snapshot.json'),
  ).catch(async () => {
    await fs.writeFile(
      path.join(outDir, 'manifest.snapshot.json'),
      JSON.stringify(manifest, null, 2),
      'utf8',
    );
  });

  await build({
    plugins: [createDirectRuntimeExternalPlugin()],
    stdin: {
      contents: createFactoryWrapper({
        entryImportPath,
        pluginId,
      }),
      resolveDir: srcDir,
      sourcefile: '__factory_entry__.ts',
      loader: 'ts',
    },
    outdir: path.join(outDir, 'runtime'),
    entryNames: 'index',
    bundle: true,
    format: 'esm',
    platform: 'browser',
    target: ['es2022'],
    sourcemap: true,
    splitting: true,
    metafile: true,
    chunkNames: 'chunks/[name]-[hash]',
    assetNames: 'assets/[name]-[hash]',
  });

  const sandboxBuildResult = resourceConfig
    ? await build({
        entryPoints: [resourceEntryFile],
        plugins: [createResourceProgramExternalPlugin()],
        outfile: path.join(outDir, sandboxEntry),
        bundle: true,
        format: 'cjs',
        platform: 'browser',
        target: ['es2022'],
        sourcemap: false,
        splitting: false,
        metafile: true,
        assetNames: 'assets/[name]-[hash]',
      })
    : await build({
        external: externalDependencies,
        plugins: [createSandboxRuntimeAliasPlugin(), createSandboxRuntimeExternalPlugin()],
        stdin: {
          contents: createFactoryWrapper({
            entryImportPath,
            pluginId,
          }),
          resolveDir: srcDir,
          sourcefile: '__sandbox_entry__.ts',
          loader: 'ts',
        },
        outfile: path.join(outDir, sandboxEntry),
        bundle: true,
        format: 'cjs',
        platform: 'browser',
        target: ['es2022'],
        sourcemap: false,
        splitting: false,
        metafile: true,
        assetNames: 'assets/[name]-[hash]',
      });

  const runtimeEntryPath = path.join(outDir, sandboxEntry);
  const runtimeEntry = await fs.readFile(runtimeEntryPath);
  const bundleHash = `sha256:${crypto.createHash('sha256').update(runtimeEntry).digest('hex')}`;
  const integrity = `sha384-${crypto.createHash('sha384').update(runtimeEntry).digest('base64')}`;

  const runtimeDependencies = collectRuntimeDependencies(sandboxBuildResult.metafile);
  await copyPluginStaticAssets(srcDir, outDir, staticAssets);
  const display = await prebuildPluginDisplay(entryFile, outDir);
  const optionsMeta = await extractPluginOptionsDefinition(manifest, entryFile, outDir);
  const runtimeManifest = {
    pluginId,
    version,
    releaseId,
    bundleHash,
    integrity,
    sandboxEntry,
    ...(resourceConfig
      ? {
          runtime: 'resources-v1',
          resourceProgram: {
            entry: sandboxEntry,
            permissions: resourceConfig.permissions,
          },
        }
      : {}),
    staticAssets,
    ...optionsMeta,
    ...display,
    externalDependencies: runtimeDependencies.externalDependencies,
    bundledDependencies: runtimeDependencies.bundledDependencies,
  };
  await fs.writeFile(
    path.join(outDir, 'runtime-manifest.json'),
    JSON.stringify(runtimeManifest, null, 2),
    'utf8',
  );
}

main().catch((error) => {
  console.error(error instanceof Error ? error.message : String(error));
  process.exit(1);
});
