import { Injectable } from '@angular/core';
import { httpResource } from '@angular/common/http';
import { ServerInfo } from './models';

@Injectable({ providedIn: 'root' })
export class InfoService {
  /** Server version, LAN URLs and whether this browser runs on the TO laptop. */
  readonly info = httpResource<ServerInfo>(() => '/api/info');
}
