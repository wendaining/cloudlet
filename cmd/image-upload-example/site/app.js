import { apiOrigin } from './config.js';

const form = document.querySelector('form');
const fileInput = document.querySelector('#image');
const submit = form.querySelector('button');
const status = document.querySelector('[role="status"]');
const list = document.querySelector('ul');

async function refresh() {
  const response = await fetch(new URL('/images', apiOrigin));
  if (!response.ok) throw new Error('无法加载图片列表');
  const records = await response.json();
  const items = records.map(({ id, created_at }) => {
    const item = document.createElement('li');
    const image = document.createElement('img');
    const date = document.createElement('time');
    image.src = new URL('/images/' + encodeURIComponent(id), apiOrigin);
    image.alt = '已上传图片';
    image.loading = 'lazy';
    date.dateTime = created_at;
    date.textContent = new Date(created_at).toLocaleString('zh-CN');
    item.append(image, date);
    return item;
  });
  list.replaceChildren(...items);
  status.textContent = records.length ? `已加载 ${records.length} 张图片` : '还没有上传图片';
}

form.addEventListener('submit', async (event) => {
  event.preventDefault();
  const file = fileInput.files[0];
  if (!file) return;
  submit.disabled = true;
  let uploaded = false;
  try {
    if (file.size > 5 * 1024 * 1024) throw new Error('图片不能超过 5 MiB');
    status.textContent = '正在上传';
    const response = await fetch(new URL('/images', apiOrigin), {
      method: 'POST',
      headers: { 'Content-Type': 'application/octet-stream' },
      body: file,
    });
    if (!response.ok) throw new Error((await response.text()).trim() || '上传失败');
    uploaded = true;
    form.reset();
    await refresh();
    status.textContent = '图片已上传';
  } catch (error) {
    status.textContent = uploaded ? '图片已上传，请刷新页面查看' : error.message;
  } finally {
    submit.disabled = false;
  }
});

try {
  const url = new URL(apiOrigin);
  if (!['http:', 'https:'].includes(url.protocol) || url.origin !== apiOrigin) {
    throw new Error('请在 config.js 中填写图片 API 的完整来源');
  }
  submit.disabled = false;
  await refresh();
} catch (error) {
  status.textContent = error.message;
}
