import { createApp } from 'vue'
import App from './App.vue'
import './style.css'
import { bootstrap } from './lib/store'

void bootstrap()
createApp(App).mount('#app')
