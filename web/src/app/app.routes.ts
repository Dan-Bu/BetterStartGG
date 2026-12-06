import { Routes } from '@angular/router';

export const routes: Routes = [
  { path: '', loadComponent: () => import('./pages/home/home').then((m) => m.Home) },
  { path: 'setup', loadComponent: () => import('./pages/setup/setup').then((m) => m.Setup) },
  { path: 'event/:eventId', loadComponent: () => import('./pages/event/event').then((m) => m.EventPage) },
  { path: 'to', loadComponent: () => import('./pages/to/to').then((m) => m.ToDashboard) },
  { path: 'screen', loadComponent: () => import('./pages/screen/screen').then((m) => m.Screen) },
  { path: '**', redirectTo: '' },
];
