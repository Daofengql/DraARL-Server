import {
  Box,
  Divider,
  FormControl,
  FormControlLabel,
  InputLabel,
  MenuItem,
  Paper,
  Select,
  Slider,
  Switch,
  Typography,
} from '@mui/material'
import {
  AUDIO_VOLUME_MAX,
  AUDIO_VOLUME_MIN,
  DAC_VOLUME_DEFAULT,
  TOT_SECONDS_OPTIONS,
  normalizeAudioVolume,
  normalizeTotSeconds,
  type RadioConfigForm,
} from '../../../utils/radioConfig'

interface NetRadioConfigCardProps {
  value: RadioConfigForm
  onChange: (next: RadioConfigForm) => void
}

export function NetRadioConfigCard({ value, onChange }: NetRadioConfigCardProps) {
  const totOptions = TOT_SECONDS_OPTIONS.some((opt) => opt.value === value.totSeconds)
    ? TOT_SECONDS_OPTIONS
    : [...TOT_SECONDS_OPTIONS, { value: value.totSeconds, label: `${value.totSeconds} 秒` }].sort((a, b) => a.value - b.value)

  return (
    <Paper variant="outlined" sx={{ p: 2 }}>
      <Typography variant="subtitle2" sx={{ mb: 1.5 }}>
        播放音量
      </Typography>
      <Box sx={{ px: 1, mb: 1 }}>
        <Box sx={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', mb: 0.5 }}>
          <Typography variant="body2" color="text.secondary">
            DAC 音量
          </Typography>
          <Typography variant="body2" fontWeight={600}>
            {value.dacVolume}%
          </Typography>
        </Box>
        <Slider
          value={value.dacVolume}
          min={AUDIO_VOLUME_MIN}
          max={AUDIO_VOLUME_MAX}
          step={5}
          aria-label="DAC 音量"
          onChange={(_, next) => {
            if (typeof next === 'number') {
              onChange({ ...value, dacVolume: normalizeAudioVolume(next, DAC_VOLUME_DEFAULT) })
            }
          }}
        />
      </Box>

      <Divider sx={{ my: 2 }} />
      <Typography variant="subtitle2" sx={{ mb: 1 }}>
        公网对讲机本地行为
      </Typography>
      <Box sx={{ display: 'grid', gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))' }, gap: 1 }}>
        <FormControlLabel
          control={(
            <Switch
              checked={value.pttToggleMode}
              onChange={(event) => onChange({ ...value, pttToggleMode: event.target.checked })}
            />
          )}
          label="点按切换发射"
        />
        <FormControlLabel
          control={(
            <Switch
              checked={value.volDownAsPtt}
              onChange={(event) => onChange({ ...value, volDownAsPtt: event.target.checked })}
            />
          )}
          label="音量下键作 PTT"
        />
        <FormControlLabel
          control={(
            <Switch
              checked={value.speakerphone}
              onChange={(event) => onChange({ ...value, speakerphone: event.target.checked })}
            />
          )}
          label="外放扬声器"
        />
        <FormControlLabel
          control={(
            <Switch
              checked={value.rogerBeep}
              onChange={(event) => onChange({ ...value, rogerBeep: event.target.checked })}
            />
          )}
          label="PTT 提示音"
        />
        <FormControlLabel
          control={(
            <Switch
              checked={value.ttsEnabled}
              onChange={(event) => onChange({ ...value, ttsEnabled: event.target.checked })}
            />
          )}
          label="TTS 语音播报"
        />
      </Box>

      <Divider sx={{ my: 2 }} />
      <Box sx={{ maxWidth: 280 }}>
        <FormControl fullWidth>
          <InputLabel id="netradio-tot-seconds-label">发射超时保护 (TOT)</InputLabel>
          <Select
            labelId="netradio-tot-seconds-label"
            label="发射超时保护 (TOT)"
            value={value.totSeconds}
            onChange={(event) => onChange({ ...value, totSeconds: normalizeTotSeconds(Number(event.target.value)) })}
          >
            {totOptions.map((opt) => (
              <MenuItem key={opt.value} value={opt.value}>{opt.label}</MenuItem>
            ))}
          </Select>
        </FormControl>
      </Box>
    </Paper>
  )
}
