import type { Dispatch, SetStateAction } from 'react'
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  Chip,
  Divider,
  FormControl,
  FormControlLabel,
  Link,
  Radio,
  RadioGroup,
  Switch,
  TextField,
  Typography,
} from '@mui/material'
import Save from '@mui/icons-material/Save'
import { TabPanel } from '../../components/common/TabPanel'
import type { CaptchaConfig, CaptchaProvider } from './types'

interface CaptchaTabProps {
  value: number
  tabIndex?: number
  config: CaptchaConfig
  setConfig: Dispatch<SetStateAction<CaptchaConfig>>
  loading: boolean
  onSave: () => void
}

export function CaptchaTab({
  value,
  tabIndex = 6,
  config,
  setConfig,
  loading,
  onSave,
}: CaptchaTabProps) {
  const isGeetest = config.provider === 'geetest'

  return (
    <TabPanel value={value} index={tabIndex}>
      <Box sx={{ px: 2, maxWidth: 680 }}>
        <Card>
          <CardContent>
            <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 1, flexWrap: 'wrap', mb: 0.5 }}>
              <Typography component="h2" variant="h6">验证码设置</Typography>
              <Chip size="small" label={`版本 v${config.revision}`} variant="outlined" />
            </Box>
            <Typography variant="body2" color="text.secondary" sx={{ mb: 3 }}>
              选择登录、发送邮箱验证码等入口使用的人机验证方式。切换方式后会立即使旧的验证挑战失效。
            </Typography>

            <FormControl component="fieldset" sx={{ width: '100%' }}>
              <RadioGroup
                value={config.provider}
                onChange={(event) => {
                  const provider = event.target.value as CaptchaProvider
                  setConfig((prev) => ({ ...prev, provider }))
                }}
              >
                <FormControlLabel
                  value="system"
                  control={<Radio />}
                  label="系统图片验证码（默认，无外部依赖）"
                />
                <FormControlLabel
                  value="geetest"
                  control={<Radio />}
                  label="极验行为验证 4.0（Geetest v4 SDK）"
                />
              </RadioGroup>
            </FormControl>

            {isGeetest && (
              <Box sx={{ display: 'flex', flexDirection: 'column', gap: 2, mt: 2 }}>
                <Alert severity="warning">
                  开启极验 v4 后，旧版原生 Android 客户端仍按图片验证码解析 <code>/api/captcha</code>，账号密码登录可能受影响；移动端可通过扫码登录或 SSO 正常接入。
                </Alert>
                <Alert severity="info">
                  请前往极验控制台创建「行为验证 4.0」验证单元并填写对应参数，接入文档见{' '}
                  <Link href="https://docs.geetest.com/gt4/start/" target="_blank" rel="noopener noreferrer">
                    极验 v4 开发文档
                  </Link>
                  。密钥在服务端使用 AES-GCM 静态加密存储，不会在接口中明文回显。
                </Alert>
                <TextField
                  label="Captcha ID"
                  fullWidth
                  value={config.geetest_captcha_id}
                  onChange={(event) => setConfig((prev) => ({ ...prev, geetest_captcha_id: event.target.value }))}
                  placeholder="32 位十六进制字符串"
                  helperText="极验 v4 公开验证 ID，浏览器 SDK 初始化时使用"
                  autoComplete="off"
                />
                <Box>
                  <Box sx={{ display: 'flex', alignItems: 'center', gap: 1, mb: 1 }}>
                    <Typography variant="body2" color="text.secondary">
                      Captcha Key（服务端密钥）
                    </Typography>
                    <Chip
                      size="small"
                      color={config.geetest_key_configured && !config.clear_geetest_key ? 'success' : 'default'}
                      label={config.geetest_key_configured && !config.clear_geetest_key ? '已配置' : '未配置'}
                    />
                  </Box>
                  <TextField
                    label="Captcha Key"
                    type="password"
                    fullWidth
                    disabled={config.clear_geetest_key}
                    value={config.geetest_captcha_key}
                    onChange={(event) => setConfig((prev) => ({ ...prev, geetest_captcha_key: event.target.value }))}
                    placeholder={config.geetest_key_configured ? '留空表示保持现有密钥不变' : '请输入极验服务端密钥'}
                    helperText="仅用于服务端 HMAC-SHA256 核验，保存后会自动清空输入框"
                    autoComplete="new-password"
                  />
                </Box>
              </Box>
            )}

            {config.geetest_key_configured && (
              <Box sx={{ mt: 2 }}>
                <FormControlLabel
                  control={
                    <Switch
                      checked={config.clear_geetest_key}
                      onChange={(event) => setConfig((prev) => ({
                        ...prev,
                        clear_geetest_key: event.target.checked,
                        geetest_captcha_key: event.target.checked ? '' : prev.geetest_captcha_key,
                      }))}
                    />
                  }
                  label="保存时清除已保存的极验 Captcha Key"
                />
              </Box>
            )}

            <Divider sx={{ my: 3 }} />
            <Box sx={{ display: 'flex', justifyContent: 'flex-end' }}>
              <Button variant="contained" startIcon={<Save />} onClick={onSave} disabled={loading}>
                保存
              </Button>
            </Box>
          </CardContent>
        </Card>
      </Box>
    </TabPanel>
  )
}
