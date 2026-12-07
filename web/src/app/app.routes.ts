import { Routes } from '@angular/router';

export const routes: Routes = [
  { path: '', loadComponent: () => import('./pages/home/home').then((m) => m.Home) },
  { path: 'setup', loadComponent: () => import('./pages/setup/setup').then((m) => m.Setup) },
  { path: 'event/:eventId', loadComponent: () => import('./pages/event/event').then((m) => m.EventPage) },
  { path: 'report', loadComponent: () => import('./pages/report/report').then((m) => m.ReportPage) },
  { path: 'to', loadComponent: () => import('./pages/to/to').then((m) => m.ToDashboard) },
  {
    path: 'event/:eventId/seeding/:phaseId',
    loadComponent: () => import('./pages/seeding/seeding').then((m) => m.SeedingPage),
  },
  { path: 'ladder', loadComponent: () => import('./pages/ladder/ladder').then((m) => m.LadderPage) },
  { path: 'ladder/manage', loadComponent: () => import('./pages/ladder/manage').then((m) => m.LadderManage) },
  { path: 'screen', loadComponent: () => import('./pages/screen/screen').then((m) => m.Screen) },
  { path: '**', redirectTo: '' },
];
