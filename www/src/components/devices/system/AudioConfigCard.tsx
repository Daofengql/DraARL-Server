import { Box, Divider, FormControl, FormControlLabel, InputLabel, MenuItem, Paper, Select, Switch, TextField, Typography } from '@mui/material'
import {
  ADC_GAIN_MAX_DB,
  ADC_GAIN_MIN_DB,
  ADC_GAIN_STEP_DB,
  ADC_VOLUME_DEFAULT,
  AUDIO_VOLUME_MAX,
  AUDIO_VOLUME_MIN,
  BLE_KEY_OPTIONS,
  DAC_VOLUME_DEFAULT,
  OLED_BRIGHTNESS_OPTIONS,
  OLED_SLEEP_OPTIONS,
  normalizeAdcGainDb,
  normalizeAudioVolume,
  normalizeBleKey,
  normalizeOledBrightness,
  normalizeOledSleepS,
  type RadioConfigForm,
} from '../../../utils/radioConfig'

interface AudioConfigCardProps {
  value: RadioConfigForm
  onChange: (next: RadioConfigForm) => void
  showIOPolarity: boolean
  showBox32Settings?: boolean
}

export function AudioConfigCard({ value, onChange, showIOPolarity, showBox32Settings = false }: AudioConfigCardProps) {
  const updateAudioNumber = (
    field: 'adcGainDb' | 'adcVolume' | 'dacVolume',
    rawValue: string,
  ) => {
    if (rawValue.trim() === '') {
      return
    }

    const parsed = Number(rawValue)
    if (!Number.isFinite(parsed)) {
      return
    }

    const nextValue = field === 'adcGainDb'
      ? normalizeAdcGainDb(parsed)
      : normalizeAudioVolume(parsed, field === 'adcVolume' ? ADC_VOLUME_DEFAULT : DAC_VOLUME_DEFAULT)
    onChange({ ...value, [field]: nextValue })
  }

  const sleepOptions = OLED_SLEEP_OPTIONS.some((opt) => opt.value === value.oledSleepS)
    ? OLED_SLEEP_OPTIONS
    : [...OLED_SLEEP_OPTIONS, { value: value.oledSleepS, label: `${value.oledSleepS} 秒` }].sort((a, b) => a.value - b.value)

  return (
    <Paper variant="outlined" sx={{ p: 2 }}>
      <Typography variant="subtitle2" sx={{ mb: 1.5 }}>
        音频电平
      </Typography>
      <Box sx={{ display: 'grid', gridTemplateColumns: { xs: '1fr', md: 'repeat(3, minmax(0, 1fr))' }, gap: 2 }}>
        <TextField
          fullWidth
          type="number"
          label="ADC 增益 (dB)"
          value={value.adcGainDb}
          onChange={(event) => updateAudioNumber('adcGainDb', event.target.value)}
          slotProps={{ htmlInput: { min: ADC_GAIN_MIN_DB, max: ADC_GAIN_MAX_DB, step: ADC_GAIN_STEP_DB } }}
          helperText={`${ADC_GAIN_MIN_DB}-${ADC_GAIN_MAX_DB} dB，${ADC_GAIN_STEP_DB} dB 步进`}
        />
        <TextField
          fullWidth
          type="number"
          label="ADC 音量"
          value={value.adcVolume}
          onChange={(event) => updateAudioNumber('adcVolume', event.target.value)}
          slotProps={{ htmlInput: { min: AUDIO_VOLUME_MIN, max: AUDIO_VOLUME_MAX, step: 1 } }}
          helperText={`${AUDIO_VOLUME_MIN}-${AUDIO_VOLUME_MAX}`}
        />
        <TextField
          fullWidth
          type="number"
          label="DAC 音量"
          value={value.dacVolume}
          onChange={(event) => updateAudioNumber('dacVolume', event.target.value)}
          slotProps={{ htmlInput: { min: AUDIO_VOLUME_MIN, max: AUDIO_VOLUME_MAX, step: 1 } }}
          helperText={`${AUDIO_VOLUME_MIN}-${AUDIO_VOLUME_MAX}`}
        />
      </Box>
      {showIOPolarity && (
        <>
          <Divider sx={{ my: 2 }} />
          <Typography variant="subtitle2" sx={{ mb: 1 }}>
            GPIO 极性
          </Typography>
          <Box sx={{ display: 'flex', flexDirection: { xs: 'column', sm: 'row' }, gap: { xs: 0, sm: 3 } }}>
            <FormControlLabel
              control={(
                <Switch
                  checked={value.sqlActiveHigh}
                  onChange={(event) => onChange({ ...value, sqlActiveHigh: event.target.checked })}
                />
              )}
              label="SQL 高电平触发"
            />
            <FormControlLabel
              control={(
                <Switch
                  checked={value.pttActiveHigh}
                  onChange={(event) => onChange({ ...value, pttActiveHigh: event.target.checked })}
                />
              )}
              label="PTT 高电平发送"
            />
          </Box>
        </>
      )}
      {showBox32Settings && (
        <>
          <Divider sx={{ my: 2 }} />
          <Typography variant="subtitle2" sx={{ mb: 1.5 }}>
            OLED 屏幕
          </Typography>
          <Box sx={{ display: 'grid', gridTemplateColumns: { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))' }, gap: 2 }}>
            <FormControl fullWidth>
              <InputLabel id="box32-oled-brightness-label">OLED 亮度</InputLabel>
              <Select
                labelId="box32-oled-brightness-label"
                label="OLED 亮度"
                value={value.oledBrightness}
                onChange={(event) => onChange({ ...value, oledBrightness: normalizeOledBrightness(Number(event.target.value)) })}
              >
                {OLED_BRIGHTNESS_OPTIONS.map((pct) => (
                  <MenuItem key={pct} value={pct}>{pct}%{pct === 50 ? '（默认）' : ''}</MenuItem>
                ))}
              </Select>
            </FormControl>
            <FormControl fullWidth>
              <InputLabel id="box32-oled-sleep-label">自动息屏</InputLabel>
              <Select
                labelId="box32-oled-sleep-label"
                label="自动息屏"
                value={value.oledSleepS}
                onChange={(event) => onChange({ ...value, oledSleepS: normalizeOledSleepS(Number(event.target.value)) })}
              >
                {sleepOptions.map((opt) => (
                  <MenuItem key={opt.value} value={opt.value}>{opt.label}</MenuItem>
                ))}
              </Select>
            </FormControl>
          </Box>
          <Divider sx={{ my: 2 }} />
          <Typography variant="subtitle2" sx={{ mb: 1.5 }}>
            BLE PTT（蓝牙键盘触发）
          </Typography>
          <Box sx={{ display: 'grid', gridTemplateColumns: { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))' }, gap: 2, alignItems: 'center' }}>
            <FormControlLabel
              control={(
                <Switch
                  checked={value.bleEnabled}
                  onChange={(event) => onChange({ ...value, bleEnabled: event.target.checked })}
                />
              )}
              label="启用 BLE HID PTT"
            />
            <FormControl fullWidth>
              <InputLabel id="box32-ble-key-label">PTT 触发按键</InputLabel>
              <Select
                labelId="box32-ble-key-label"
                label="PTT 触发按键"
                value={value.bleKey}
                onChange={(event) => onChange({ ...value, bleKey: normalizeBleKey(Number(event.target.value)) })}
              >
                {BLE_KEY_OPTIONS.map((opt) => (
                  <MenuItem key={opt.value} value={opt.value}>{opt.label}{opt.value === 104 ? '（默认）' : ''}</MenuItem>
                ))}
              </Select>
            </FormControl>
          </Box>
        </>
      )}
    </Paper>
  )
}
